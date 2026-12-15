package tui

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
	"github.com/Necho-dev/govmc-cli/internal/target"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func TestTUIDeleteRejectsPoweredOnVM(t *testing.T) {
	app := tview.NewApplication()
	pages := tview.NewPages()
	previous := tview.NewTable()
	pages.AddPage("main", previous, true, true)
	openTUIDelete(context.Background(), app, pages, previous, target.Target{Name: "lab"}, esxi.VMInfo{ID: "vm-1", Name: "web", PowerState: "poweredOn"}, "en", func(esxi.VMDeletePlan) {
		t.Fatal("powered-on VM must not be deleted")
	})
	if !pages.HasPage("vm-delete-unavailable") {
		t.Fatal("expected vm-delete-unavailable dialog for powered-on VM")
	}
}

func TestTUIDeleteTwoStepPreviewAndNameConfirmation(t *testing.T) {
	app := tview.NewApplication()
	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	app.SetScreen(screen)
	pages := tview.NewPages()
	previous := tview.NewTable()
	pages.AddPage("main", previous, true, true)
	app.SetRoot(pages, true)

	doneRun := make(chan struct{})
	go func() {
		defer close(doneRun)
		_ = app.Run()
	}()
	defer func() {
		app.Stop()
		<-doneRun
	}()

	plan := esxi.VMDeletePlan{
		ID:    "vm-42",
		Name:  "app-node",
		VMX:   "[ds1] app-node/app-node.vmx",
		Files: []string{"[ds1] app-node/app-node.vmx", "[ds1] app-node/disk.vmdk"},
	}

	var executed atomic.Int32
	deletedCh := make(chan esxi.VMDeletePlan, 1)

	// Open preview (Step 1) and cancel with Escape.
	ready := make(chan struct{})
	app.QueueUpdateDraw(func() {
		openTUIDeletePreview(context.Background(), app, pages, previous, target.Target{Name: "lab"}, plan, "en", func(context.Context) error {
			executed.Add(1)
			return nil
		}, func(p esxi.VMDeletePlan) {
			deletedCh <- p
		})
		close(ready)
	})
	<-ready

	checked := make(chan bool, 1)
	app.QueueUpdateDraw(func() {
		checked <- pages.HasPage("vm-delete-preview")
		app.GetFocus().InputHandler()(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone), func(tview.Primitive) {})
	})
	if !<-checked {
		t.Fatal("expected vm-delete-preview page")
	}
	if executed.Load() != 0 {
		t.Fatal("cancel must not execute deletion")
	}

	// Open preview (Step 1), confirm with 'y' to reach Step 2 (name input).
	step2Ready := make(chan bool, 1)
	app.QueueUpdateDraw(func() {
		openTUIDeletePreview(context.Background(), app, pages, previous, target.Target{Name: "lab"}, plan, "en", func(context.Context) error {
			executed.Add(1)
			return nil
		}, func(p esxi.VMDeletePlan) {
			deletedCh <- p
		})
		app.GetFocus().InputHandler()(tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone), func(tview.Primitive) {})
		step2Ready <- pages.HasPage("vm-delete-confirm")
	})
	if !<-step2Ready {
		t.Fatal("expected vm-delete-confirm dialog after preview confirmation")
	}
	if executed.Load() != 0 {
		t.Fatal("step 1 confirmation alone must not execute deletion")
	}

	// Wrong VM name must not delete.
	stillOpen := make(chan bool, 1)
	app.QueueUpdateDraw(func() {
		input := app.GetFocus().(*tview.InputField)
		input.SetText("wrong-name")
		// Tab from input -> Cancel -> Delete button, then press Enter.
		for _, key := range []tcell.Key{tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter} {
			app.GetFocus().InputHandler()(tcell.NewEventKey(key, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
		}
		stillOpen <- pages.HasPage("vm-delete-confirm")
	})
	if !<-stillOpen {
		t.Fatal("expected vm-delete-confirm to stay open on wrong VM name")
	}
	if executed.Load() != 0 {
		t.Fatal("wrong VM name must not execute deletion")
	}

	// Exact VM name executes deletion and invokes onDeleted.
	app.QueueUpdateDraw(func() {
		// Tab from Delete button back to input field.
		app.GetFocus().InputHandler()(tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
		input := app.GetFocus().(*tview.InputField)
		input.SetText(plan.Name)
		for _, key := range []tcell.Key{tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter} {
			app.GetFocus().InputHandler()(tcell.NewEventKey(key, 0, tcell.ModNone), func(p tview.Primitive) { app.SetFocus(p) })
		}
	})
	select {
	case got := <-deletedCh:
		if got.ID != plan.ID || executed.Load() != 1 {
			t.Fatalf("unexpected delete callback: plan=%+v executed=%d", got, executed.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for deletion callback")
	}
}
