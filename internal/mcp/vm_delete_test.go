package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/vim25/types"
)

func TestVMDeleteRequiresEffectiveReadwriteAndTwoCalls(t *testing.T) {
	for _, tc := range []struct {
		name, global, profile, args, want string
	}{
		{"readonly preview", Readonly, Readonly, `{"id":"2"}`, "mcp_readonly"},
		{"readonly selected profile", Readwrite, Readonly, `{"id":"2","confirm":true,"confirmationToken":"receipt"}`, "mcp_readonly"},
		{"readonly global ceiling", Readonly, Readwrite, `{"id":"2"}`, "mcp_readonly"},
		{"confirmation alone", Readwrite, Readwrite, `{"id":"2","confirm":true}`, "separate preview call"},
		{"token alone", Readwrite, Readwrite, `{"id":"2","confirmationToken":"receipt"}`, "confirm=true"},
		{"boolean required", Readwrite, Readwrite, `{"id":"2","confirmationToken":"receipt","confirm":"true"}`, "must be a boolean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connect := func(context.Context, string) (*esxi.Client, string, func(), error) {
				t.Fatal("denied request dialed ESXi")
				return nil, "", nil, nil
			}
			out, err := HandleConfigured(context.Background(), vmDeleteRPC(tc.args), connect, tc.global,
				func(string) (string, error) { return tc.profile, nil })
			if err != nil || !strings.Contains(string(out), tc.want) || !strings.Contains(string(out), `"isError":true`) {
				t.Fatalf("response = %s, err = %v", out, err)
			}
		})
	}
}

func TestVMDeleteConfirmationIsBoundAndSingleUse(t *testing.T) {
	store := &vmDeleteConfirmations{pending: make(map[string]vmDeleteConfirmation)}
	now := time.Now()
	plan := esxi.VMDeletePlan{ID: "2"}
	receipt := vmDeleteConfirmation{"lab", "https://old-host", plan, now.Add(vmDeleteConfirmationTTL)}
	token, err := store.issue(receipt, now)
	if err != nil {
		t.Fatal(err)
	}
	req := vmDeleteRequest{id: "2", token: token, confirm: true}
	for _, target := range []struct {
		profile, endpoint, id string
		at                    time.Time
	}{
		{"production", receipt.endpoint, "2", now},
		{"lab", "https://new-host", "2", now},
		{"lab", receipt.endpoint, "3", now},
		{"lab", receipt.endpoint, "2", receipt.expires},
	} {
		attempt := req
		attempt.id = target.id
		if _, err := store.consume(attempt, target.profile, target.endpoint, target.at); err == nil {
			t.Fatalf("token accepted for %+v", target)
		}
	}
	if actual, err := store.consume(req, receipt.profile, receipt.endpoint, now); err != nil || actual.ID != plan.ID {
		t.Fatalf("valid token did not resolve plan: %+v %v", actual, err)
	}
	if _, err := store.consume(req, receipt.profile, receipt.endpoint, now); err == nil {
		t.Fatal("accepted replayed token")
	}
}

func TestVMDeleteStdioWorkflowOnSimulator(t *testing.T) {
	if os.Getenv("GOVMC_WEB_SIM_TEST") != "1" {
		t.Skip("local simulator opt-in")
	}
	ctx := WithVMDeleteConfirmations(context.Background())
	model := simulator.ESX()
	model.Machine = 1
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Remove)
	server := model.Service.NewServer()
	t.Cleanup(server.Close)
	password, _ := server.URL.User.Password()
	client, err := esxi.Dial(ctx, server.URL.String(), server.URL.User.Username(), password, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Gov.Logout(ctx) })
	vms, err := client.ListVMs(ctx, false)
	if err != nil || len(vms) != 1 {
		t.Fatalf("expected one fixture VM: %v, %v", vms, err)
	}
	fixture := vms[0]
	connect := func(context.Context, string) (*esxi.Client, string, func(), error) {
		return client, "fixture", func() {}, nil
	}
	call := func(args map[string]any, wantError bool) string {
		t.Helper()
		payload, _ := json.Marshal(args)
		out, err := HandleConfigured(ctx, vmDeleteRPC(string(payload)), connect, Readwrite)
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err := json.Unmarshal(out, &response); err != nil || len(response.Result.Content) == 0 || response.Result.IsError != wantError {
			t.Fatalf("unexpected response: %s, %v", out, err)
		}
		return response.Result.Content[0].Text
	}
	if got := call(map[string]any{"id": fixture.ID}, true); !strings.Contains(got, "powered off") {
		t.Fatalf("powered-on target was rejected for the wrong reason: %s", got)
	}
	if err := client.Power(ctx, fixture.ID, "off", true); err != nil {
		t.Fatal(err)
	}
	preview := func() map[string]any {
		var receipt struct {
			VM                esxi.VMDeletePlan
			ConfirmationToken string
		}
		reply := call(map[string]any{"id": fixture.Name}, false)
		if err := json.Unmarshal([]byte(reply), &receipt); err != nil || receipt.VM.ID != fixture.ID || receipt.ConfirmationToken == "" {
			t.Fatalf("invalid preview: %s, %v", reply, err)
		}
		return map[string]any{"id": receipt.VM.ID, "confirm": true, "confirmationToken": receipt.ConfirmationToken}
	}
	args := preview()
	vm, err := client.GetVM(ctx, fixture.ID)
	if err != nil {
		t.Fatalf("preview changed the VM: %v", err)
	}
	task, err := vm.Obj.Reconfigure(ctx, types.VirtualMachineConfigSpec{Annotation: "changed after preview"})
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if got := call(args, true); !strings.Contains(got, "changed since preview") {
		t.Fatalf("stale preview rejected for the wrong reason: %s", got)
	}
	args = preview()
	if got := call(args, false); !strings.Contains(got, `"stage": "deleted"`) {
		t.Fatalf("unexpected deletion receipt: %s", got)
	}
	_, err = client.GetVM(ctx, fixture.ID)
	var vmErr *esxi.Error
	if !errors.As(err, &vmErr) || vmErr.Status != 404 {
		t.Fatalf("fixture VM still present or unexpected error: %v", err)
	}
	var backing object.DatastorePath
	if len(fixture.Disks) == 0 || !backing.FromString(fixture.Disks[0].FileName) {
		t.Fatal("missing datastore fixture disk")
	}
	if _, err := client.FSList(ctx, backing.Datastore, path.Dir(backing.Path), "all"); err == nil {
		t.Fatal("fixture VM datastore directory still exists")
	}
	call(args, true)
}

func vmDeleteRPC(args string) []byte {
	return []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"esxi_vm_delete","arguments":` + args + `}}`)
}
