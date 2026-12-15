package command

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
	"github.com/vmware/govmomi/simulator"
)

func TestVMDeleteNonInteractiveRequiresYesBeforeDial(t *testing.T) {
	cmd := New("--language", "en")
	cmd.SetArgs([]string{"vm", "delete", "fixture"})
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "requires --yes") {
		t.Fatalf("expected pre-dial --yes error, got: %v", err)
	}
}

func TestVMDeleteDryRunAndTwoStepConfirmationOnSimulator(t *testing.T) {
	ctx := context.Background()
	model := simulator.ESX()
	model.Machine = 1
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Remove)
	model.Service.TLS = new(tls.Config)
	server := model.Service.NewServer()
	t.Cleanup(server.Close)

	password, _ := server.URL.User.Password()
	endpoint := *server.URL
	endpoint.User = nil
	client, err := esxi.Dial(ctx, endpoint.String(), server.URL.User.Username(), password, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Gov.Logout(ctx) })

	vms, err := client.ListVMs(ctx, false)
	if err != nil || len(vms) != 1 {
		t.Fatalf("expected one fixture VM: %v, %v", vms, err)
	}
	fixture := vms[0]
	if fixture.PowerState != "poweredOff" {
		if err := client.Power(ctx, fixture.ID, "off", true); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("ESXI_URL", endpoint.String())
	t.Setenv("ESXI_USERNAME", server.URL.User.Username())
	t.Setenv("ESXI_PASSWORD", password)
	t.Setenv("ESXI_INSECURE", "1")

	run := func(stdin string, tty bool, args ...string) (string, string, error) {
		origTTY := stdinIsTerminal
		stdinIsTerminal = func() bool { return tty }
		defer func() { stdinIsTerminal = origTTY }()

		full := append([]string{"--config", cfgPath, "--language", "en"}, args...)
		cmd := New(full...)
		cmd.SetArgs(full)
		var out, errBuf bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errBuf)
		cmd.SetIn(strings.NewReader(stdin))
		err := cmd.Execute()
		return out.String(), errBuf.String(), err
	}

	// 1. Dry-run returns preview JSON and keeps VM intact.
	out, _, err := run("", false, "--json", "vm", "delete", "--dry-run", fixture.ID)
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	var preview struct {
		Stage string            `json:"stage"`
		VM    esxi.VMDeletePlan `json:"vm"`
	}
	if err := json.Unmarshal([]byte(out), &preview); err != nil {
		t.Fatalf("decode preview: %v (%s)", err, out)
	}
	if preview.Stage != "preview" || preview.VM.ID != fixture.ID || len(preview.VM.Files) < 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	// 2. Interactive confirmation rejects wrong VM name.
	if _, _, err := run("wrong-name\ny\n", true, "vm", "delete", fixture.ID); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancellation on wrong VM name, got: %v", err)
	}

	// 3. Interactive confirmation rejects 'n' on second confirmation.
	if _, _, err := run(fixture.Name+"\nn\n", true, "vm", "delete", fixture.ID); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancellation on second prompt, got: %v", err)
	}

	// 4. Interactive two-step confirmation deletes VM when name matches and 'y' is given.
	out, _, err = run(fixture.Name+"\ny\n", true, "--json", "vm", "delete", fixture.ID)
	if err != nil {
		t.Fatalf("interactive delete failed: %v", err)
	}
	var deleted map[string]string
	if err := json.Unmarshal([]byte(out), &deleted); err != nil {
		t.Fatalf("decode deleted: %v (%s)", err, out)
	}
	if deleted["stage"] != "deleted" || deleted["id"] != fixture.ID || deleted["taskId"] == "" {
		t.Fatalf("unexpected delete response: %+v", deleted)
	}
	remaining, err := client.ListVMs(ctx, false)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected VM to be deleted, remaining=%v err=%v", remaining, err)
	}
}
