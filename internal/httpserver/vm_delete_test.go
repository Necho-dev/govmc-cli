package httpserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
	"github.com/vmware/govmomi/simulator"
)

func TestHTTPVMDeletePreviewAndTwoStepConfirmation(t *testing.T) {
	ctx := context.Background()
	model := simulator.ESX()
	model.Machine = 1
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Remove)
	model.Service.TLS = new(tls.Config)
	simServer := model.Service.NewServer()
	t.Cleanup(simServer.Close)

	password, _ := simServer.URL.User.Password()
	endpoint := *simServer.URL
	endpoint.User = nil
	client, err := esxi.Dial(ctx, endpoint.String(), simServer.URL.User.Username(), password, true)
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

	srv := &Server{ESXi: client, ProfileName: "lab", Listen: "127.0.0.1:8765"}
	handler := srv.Handler()

	call := func(vmID, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:8765/v1/vms/"+vmID, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Confirm without confirmationToken must fail.
	if rec := call(fixture.ID, `{"confirm":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without token, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Dry-run preview returns plan and confirmationToken, even if confirm=true is also set.
	rec := call(fixture.ID, `{"dryRun":true,"confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 preview, got %d: %s", rec.Code, rec.Body.String())
	}
	var preview struct {
		Stage             string            `json:"stage"`
		ConfirmationToken string            `json:"confirmationToken"`
		VM                esxi.VMDeletePlan `json:"vm"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if preview.Stage != "preview" || preview.ConfirmationToken == "" || preview.VM.ID != fixture.ID {
		t.Fatalf("unexpected preview: %+v", preview)
	}

	// 3. Token without confirm=true must fail.
	if rec := call(fixture.ID, `{"confirmationToken":"`+preview.ConfirmationToken+`"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for token without confirm, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Token with confirm=true deletes the VM.
	payload, _ := json.Marshal(map[string]any{"confirm": true, "confirmationToken": preview.ConfirmationToken})
	rec = call(fixture.ID, string(payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 delete, got %d: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"stage":"deleted"`)) {
		t.Fatalf("unexpected delete response: %s", rec.Body.String())
	}

	// 5. Replaying the consumed token fails with 409 Conflict.
	if rec := call(fixture.ID, string(payload)); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on token replay, got %d: %s", rec.Code, rec.Body.String())
	}
}
