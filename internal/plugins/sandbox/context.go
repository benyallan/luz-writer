package sandbox

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/dop251/goja"

	"github.com/benyallan/luz-writer/internal/plugins"
)

// Namespace is one member of the luz object, such as luz.metadata.
type Namespace struct {
	Name string
	// Permission is what the user must have approved for the namespace to exist.
	Permission plugins.PluginPermission
	// Build makes the object. It and the functions of the object run on the goroutine of the runtime,
	// one at a time, and must not use vm anywhere else. They must not call the Runtime either: it waits
	// for them. An interrupt does not stop them, so what may take long needs its own time limit.
	//
	// A Go error that a function returns is thrown in the script, and is found again with errors.As in
	// the error of Runtime.Call when the script does not catch it. The script sees its text.
	Build func(vm *goja.Runtime, pluginID string) *goja.Object
}

// mountLuz sets the global luz with the namespaces that gate allows, and returns their permissions.
func mountLuz(vm *goja.Runtime, pluginID string, gate *plugins.PermissionGate, ns []Namespace) ([]plugins.PluginPermission, error) {
	luz := vm.NewObject()
	var mounted []plugins.PluginPermission
	seen := map[string]bool{}
	for _, n := range ns {
		if n.Name == "" || seen[n.Name] || n.Build == nil || !n.Permission.IsKnown() {
			return nil, fmt.Errorf("sandbox: invalid or repeated namespace %q", n.Name)
		}
		seen[n.Name] = true
		if !gate.Has(pluginID, n.Permission) {
			continue
		}
		o := n.Build(vm, pluginID)
		if o == nil {
			return nil, fmt.Errorf("sandbox: namespace %q has no object", n.Name)
		}
		if err := luz.Set(n.Name, o); err != nil {
			return nil, fmt.Errorf("sandbox: namespace %q: %w", n.Name, err)
		}
		mounted = append(mounted, n.Permission)
	}
	if err := vm.Set("luz", luz); err != nil {
		return nil, errors.Join(errors.New("sandbox: set luz"), err)
	}
	return mounted, nil
}

// jsonNames shows a script only the JSON fields of a Go value, by their JSON names, and none of its
// methods. Without it an error of Go that a script catches would show all its exported members.
type jsonNames struct{}

func (jsonNames) FieldName(_ reflect.Type, f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	return name
}

func (jsonNames) MethodName(reflect.Type, reflect.Method) string { return "" }
