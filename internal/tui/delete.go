package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
	"github.com/Necho-dev/govmc-cli/internal/journal"
	"github.com/Necho-dev/govmc-cli/internal/target"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func openTUIDelete(ctx context.Context, app *tview.Application, pages *tview.Pages, previous tview.Primitive, current target.Target, vm esxi.VMInfo, lang language, onDeleted func(esxi.VMDeletePlan)) {
	if vm.PowerState != "poweredOff" {
		showTUIConfirmation(app, pages, "vm-delete-unavailable", lang.Text("Delete virtual machine"), tview.Escape(lang.Text("VM must be powered off before requesting deletion")), lang.Text("Close"), "", lang, func(int) {
			app.SetFocus(previous)
		})
		return
	}
	loadingModal := tview.NewModal().SetText(lang.Text("Loading delete preview…")).SetBackgroundColor(tuiHeader)
	pages.AddPage("vm-delete-loading", &tuiModal{loadingModal}, true, true)
	app.SetFocus(loadingModal)

	go func() {
		previewCtx, stop := context.WithTimeout(ctx, 45*time.Second)
		defer stop()
		c, err := current.Dial(previewCtx)
		var plan esxi.VMDeletePlan
		if err == nil {
			plan, err = c.PreviewVMDelete(previewCtx, vm.ID)
			target.Close(c)
		}
		if ctx.Err() != nil {
			return
		}
		app.QueueUpdateDraw(func() {
			pages.RemovePage("vm-delete-loading")
			if err != nil {
				showTUIConfirmation(app, pages, "vm-delete-error", lang.Text("Delete virtual machine"), tview.Escape(err.Error()), lang.Text("Close"), "", lang, func(int) {
					app.SetFocus(previous)
				})
				return
			}
			openTUIDeletePreview(ctx, app, pages, previous, current, plan, lang, func(executeCtx context.Context) error {
				c, err := current.Dial(executeCtx)
				if err != nil {
					return err
				}
				defer target.Close(c)
				return journal.Run(executeCtx, journal.Event{
					Source:    "tui",
					Profile:   current.Name,
					Operation: "vm.delete",
					Resource:  plan.ID,
				}, func() error {
					_, err := c.DeleteVM(executeCtx, plan.ID, plan)
					return err
				})
			}, onDeleted)
		})
	}()
}

// openTUIDeletePreview displays the dry-run file preview (Step 1) and then
// requires typing the exact VM name in a second confirmation dialog (Step 2).
func openTUIDeletePreview(ctx context.Context, app *tview.Application, pages *tview.Pages, previous tview.Primitive, current target.Target, plan esxi.VMDeletePlan, lang language, execute func(context.Context) error, onDeleted func(esxi.VMDeletePlan)) {
	var lines []string
	lines = append(lines,
		fmt.Sprintf("%s · %s", current.Name, tuiEndpoint(current)),
		fmt.Sprintf("%s (%s)", plan.Name, plan.ID),
		"VMX: "+plan.VMX,
		fmt.Sprintf("%s (%d):", lang.Text("Datastore files to delete"), len(plan.Files)),
	)
	for _, file := range plan.Files {
		lines = append(lines, "  - "+file)
	}
	lines = append(lines, "", lang.Text("Permanently deletes the VM and its datastore files. This cannot be undone."))

	showTUIConfirmation(app, pages, "vm-delete-preview", lang.Text("Delete virtual machine"), tview.Escape(strings.Join(lines, "\n")), lang.Text("Cancel"), lang.Text("Continue"), lang, func(index int) {
		if index != 1 {
			app.SetFocus(previous)
			return
		}
		openTUIDeleteFinalConfirm(ctx, app, pages, previous, plan, lang, execute, onDeleted)
	})
}

func openTUIDeleteFinalConfirm(ctx context.Context, app *tview.Application, pages *tview.Pages, previous tview.Primitive, plan esxi.VMDeletePlan, lang language, execute func(context.Context) error, onDeleted func(esxi.VMDeletePlan)) {
	surface := tcell.NewHexColor(0x12283c)
	form := tview.NewForm().
		SetLabelColor(tuiAccent).
		SetFieldBackgroundColor(tuiHeader).
		SetFieldTextColor(tuiText).
		SetButtonBackgroundColor(tuiSelect)
	form.SetBackgroundColor(surface)

	info := tuiTextView().SetText(
		tuiColor("#f27878", tview.Escape(lang.Text("Permanently deletes the VM and its datastore files. This cannot be undone."))) +
			"\n" + tview.Escape(fmt.Sprintf("%s: %s (%s)", lang.Text("Type VM name to confirm"), plan.Name, plan.ID)),
	)
	info.SetBackgroundColor(surface)

	errView := tuiTextView().SetText("")
	errView.SetBackgroundColor(surface)

	form.AddInputField(lang.Text("VM name"), "", 36, nil, nil)
	closeDialog := func() {
		pages.RemovePage("vm-delete-confirm")
		app.SetFocus(previous)
	}
	form.AddButton(lang.Text("Cancel"), closeDialog)
	form.AddButton(lang.Text("Delete virtual machine"), func() {
		typed := strings.TrimSpace(form.GetFormItem(0).(*tview.InputField).GetText())
		if typed != plan.Name {
			errView.SetText(tuiColor("#f27878", tview.Escape(lang.Text("VM name does not match"))))
			return
		}
		pages.RemovePage("vm-delete-confirm")
		deleting := tview.NewModal().SetText(lang.Text("Deleting virtual machine…")).SetBackgroundColor(tuiHeader)
		pages.AddPage("vm-delete-running", &tuiModal{deleting}, true, true)
		app.SetFocus(deleting)
		go func() {
			delCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
			defer stop()
			err := execute(delCtx)
			if ctx.Err() != nil {
				return
			}
			app.QueueUpdateDraw(func() {
				pages.RemovePage("vm-delete-running")
				if err != nil {
					showTUIConfirmation(app, pages, "vm-delete-error", lang.Text("Delete virtual machine"), tview.Escape(err.Error()), lang.Text("Close"), "", lang, func(int) {
						app.SetFocus(previous)
					})
					return
				}
				if onDeleted != nil {
					onDeleted(plan)
				}
			})
		}()
	})
	form.SetCancelFunc(closeDialog)

	content := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(info, 3, 0, false).
		AddItem(errView, 1, 0, false).
		AddItem(form, 0, 1, true)
	pages.AddPage("vm-delete-confirm", tuiEnvironmentDialog(content, lang.Text("Confirm permanent deletion"), 76, 15), true, true)
	app.SetFocus(form)
}
