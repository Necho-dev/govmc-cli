package command

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
	"github.com/Necho-dev/govmc-cli/internal/target"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var stdinIsTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func (o *options) deleteVM() *cobra.Command {
	var dry, yes bool
	cmd := o.remote("delete VM", "Permanently delete a powered-off virtual machine and its datastore files; preview with --dry-run", func(cmd *cobra.Command, args []string) error {
		if err := cobra.ExactArgs(1)(cmd, args); err != nil {
			return err
		}
		if !dry && !yes && !stdinIsTerminal() {
			return fmt.Errorf("%s", o.language.Text("VM deletion requires --yes; use --dry-run to preview"))
		}
		return nil
	}, func(ctx context.Context, cmd *cobra.Command, args []string, c *esxi.Client, t target.Target) error {
		plan, err := c.PreviewVMDelete(ctx, args[0])
		if err != nil {
			return err
		}
		endpoint := c.Endpoint()
		if dry {
			preview := map[string]any{
				"stage":    "preview",
				"profile":  t.Name,
				"endpoint": endpoint,
				"vm":       plan,
				"impact":   "Permanently deletes the VM and its datastore files.",
			}
			return o.output(cmd, preview, func(w io.Writer) {
				writeVMDeletePreview(w, o.language, t.Name, endpoint, plan)
			})
		}
		if !yes {
			writeVMDeletePreview(cmd.ErrOrStderr(), o.language, t.Name, endpoint, plan)
			reader := bufio.NewReader(cmd.InOrStdin())
			fmt.Fprintf(cmd.ErrOrStderr(), o.language.Text("Type \"%s\" to confirm permanent deletion: "), plan.Name)
			typed, _ := reader.ReadString('\n')
			if strings.TrimSpace(typed) != plan.Name {
				return fmt.Errorf("%s", o.language.Text("VM deletion cancelled"))
			}
			fmt.Fprintf(cmd.ErrOrStderr(), o.language.Text("Permanently delete %s (%s) and %d datastore files? This cannot be undone. [y/N] "), plan.Name, plan.ID, len(plan.Files))
			answer, _ := reader.ReadString('\n')
			if !strings.EqualFold(strings.TrimSpace(answer), "y") && !strings.EqualFold(strings.TrimSpace(answer), "yes") {
				return fmt.Errorf("%s", o.language.Text("VM deletion cancelled"))
			}
		}
		taskID, err := c.DeleteVM(ctx, plan.ID, plan)
		if err != nil {
			return err
		}
		deleted := map[string]string{
			"stage":   "deleted",
			"profile": t.Name,
			"id":      plan.ID,
			"name":    plan.Name,
			"taskId":  taskID,
		}
		return o.output(cmd, deleted, func(w io.Writer) {
			printLine(w, "%s: %s (%s) [task %s]", o.language.Text("Virtual machine deleted"), plan.Name, plan.ID, taskID)
		})
	})
	cmd.Flags().BoolVar(&dry, "dry-run", false, "only validate and preview; no device writes")
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm permanent VM deletion")
	return cmd
}

func writeVMDeletePreview(w io.Writer, lang language, profile, endpoint string, plan esxi.VMDeletePlan) {
	printLine(w, "%s: %s (%s)", lang.Text("Delete virtual machine"), plan.Name, plan.ID)
	if profile != "" || endpoint != "" {
		printLine(w, "%s: %s (%s)", lang.Text("Target"), profile, endpoint)
	}
	printLine(w, "VMX: %s", plan.VMX)
	printLine(w, "%s (%d):", lang.Text("Datastore files to delete"), len(plan.Files))
	for _, file := range plan.Files {
		printLine(w, "  - %s", file)
	}
	printLine(w, "%s", lang.Text("Permanently deletes the VM and its datastore files. This cannot be undone."))
}
