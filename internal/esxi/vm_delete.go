package esxi

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

type VMDeletePlan struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	InstanceUUID  string   `json:"instanceUuid"`
	BIOSUUID      string   `json:"biosUuid"`
	ConfigVersion string   `json:"configVersion"`
	VMX           string   `json:"vmx"`
	Files         []string `json:"files"`
}

func (c *Client) PreviewVMDelete(ctx context.Context, id string) (VMDeletePlan, error) {
	_, plan, err := c.inspectVMDelete(ctx, id)
	return plan, err
}

func (c *Client) DeleteVM(ctx context.Context, id string, expected VMDeletePlan) (string, error) {
	vm, actual, err := c.inspectVMDelete(ctx, id)
	if err != nil {
		return "", err
	}
	if actual.ID != expected.ID || actual.Name != expected.Name || actual.VMX != expected.VMX ||
		actual.InstanceUUID != expected.InstanceUUID || actual.BIOSUUID != expected.BIOSUUID ||
		actual.ConfigVersion != expected.ConfigVersion || !slices.Equal(actual.Files, expected.Files) {
		return "", conflict("VM or its files changed since preview; request a new preview")
	}
	task, err := vm.Obj.Destroy(ctx)
	if err != nil {
		return "", wrapVim(err)
	}
	return task.Reference().Value, wrapVim(task.Wait(ctx))
}

func (c *Client) inspectVMDelete(ctx context.Context, id string) (*ResolvedVM, VMDeletePlan, error) {
	var plan VMDeletePlan
	vm, err := c.GetVM(ctx, id)
	if err != nil {
		return nil, plan, err
	}
	if err := c.guardVM(ctx, vm); err != nil {
		return nil, plan, err
	}
	inventory, err := c.containerVMs(ctx, []string{"name", "runtime.powerState", "config.files", "config.changeVersion", "config.instanceUuid", "config.uuid", "layoutEx.file"})
	if err != nil {
		return nil, plan, err
	}
	for _, candidate := range inventory {
		if candidate.Reference() == vm.Obj.Reference() {
			plan, err = buildVMDeletePlan(vm.Info.ID, candidate, inventory)
			return vm, plan, err
		}
	}
	return nil, plan, conflict("VM disappeared while checking its files")
}

func buildVMDeletePlan(id string, vm mo.VirtualMachine, inventory []mo.VirtualMachine) (VMDeletePlan, error) {
	var plan VMDeletePlan
	if vm.Runtime.PowerState != types.VirtualMachinePowerStatePoweredOff {
		return plan, conflict("VM must be powered off before requesting deletion")
	}
	if vm.Config == nil || vm.Config.Uuid == "" || vm.Config.ChangeVersion == "" || vm.LayoutEx == nil {
		return plan, conflict("VM identity, configuration version or datastore file layout is unavailable")
	}
	vmx := vm.Config.Files.VmPathName
	var home object.DatastorePath
	if !home.FromString(vmx) || path.Dir(home.Path) == "." {
		return plan, conflict("VM must have a dedicated datastore directory")
	}
	home.Path = path.Dir(home.Path) + "/"
	directory := home.String()
	files := map[string]bool{vmx: true}
	for _, file := range vm.LayoutEx.File {
		if !strings.HasPrefix(file.Name, directory) {
			return plan, conflict("VM file is outside its home directory: %s", file.Name)
		}
		files[file.Name] = true
	}
	for _, other := range inventory {
		if other.Reference() == vm.Reference() {
			continue
		}
		if other.Config == nil || other.LayoutEx == nil {
			return plan, conflict("cannot check datastore file references for VM %s", other.Name)
		}
		if strings.HasPrefix(other.Config.Files.VmPathName, directory) {
			return plan, conflict("VM %s also uses the datastore directory", other.Name)
		}
		for _, file := range other.LayoutEx.File {
			if strings.HasPrefix(file.Name, directory) {
				return plan, conflict("VM %s references a file in the datastore directory: %s", other.Name, file.Name)
			}
		}
	}
	plan = VMDeletePlan{ID: id, Name: vm.Name, InstanceUUID: vm.Config.InstanceUuid,
		BIOSUUID: vm.Config.Uuid, ConfigVersion: vm.Config.ChangeVersion, VMX: vmx}
	for file := range files {
		plan.Files = append(plan.Files, file)
	}
	slices.Sort(plan.Files)
	return plan, nil
}
