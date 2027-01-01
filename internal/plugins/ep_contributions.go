package plugins

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/namespace"
)

// ErrInvalidContribution is wrapped by every error that CollectContributions returns.
var ErrInvalidContribution = errors.New("plugins: invalid contribution")

// ContributionSet is what the active plugins add to the Core through EP-03: by plugin id, and then in
// the order of the manifest.
type ContributionSet struct {
	// Roles are valid as the role of a block and of a semanticSpan (D-30).
	Roles           []string
	Properties      []ast.PropertyDescriptor
	PreambleOptions []solver.PreambleOption
}

// CollectContributions merges the contributions of the active plugins. What is invalid is left out and
// reported, and the rest of the plugin is still used: the role, property or option must be of the plugin
// itself, pass its own validation, be there once, and the visibleWhen of a property must name another
// one that is used (D-28). Of plugins with the same id none is used.
//
// The result and the errors do not depend on the order of active.
func CollectContributions(active []PluginManifest) (ContributionSet, []error) {
	byID := map[string][]PluginManifest{}
	for _, m := range active {
		byID[m.ID] = append(byID[m.ID], m)
	}
	var c collector
	for _, id := range slices.Sorted(maps.Keys(byID)) {
		c.plugin = id
		switch same := byID[id]; {
		case !namespace.ValidPluginID(id):
			c.report("the plugin", fmt.Errorf("%q is not a plugin id", id))
		case len(same) > 1:
			c.report("the plugin", fmt.Errorf("%d active plugins have this id", len(same)))
		default:
			c.add(same[0].Contributes)
		}
	}
	return c.set, c.errs
}

type collector struct {
	plugin string
	set    ContributionSet
	errs   []error
}

func (c *collector) report(what string, err error) {
	c.errs = append(c.errs, fmt.Errorf("%w: %s: %s: %w", ErrInvalidContribution, c.plugin, what, err))
}

func (c *collector) add(from Contributions) {
	roles := map[string]bool{}
	for _, r := range from.StructuralRoles {
		name, owned := strings.CutPrefix(r, c.plugin+".")
		switch {
		case !owned || !namespace.ValidSegment(name):
			c.report("role", fmt.Errorf("%q must be %q and one [a-z0-9-]+ segment", r, c.plugin+"."))
		case roles[r]:
			c.report("role", fmt.Errorf("%q is there twice", r))
		default:
			roles[r] = true
			c.set.Roles = append(c.set.Roles, r)
		}
	}

	c.set.Properties = append(c.set.Properties, c.properties(from.PropertySchemas)...)

	options := map[string]bool{}
	for _, o := range from.PreambleOptions {
		err := solver.ValidateOption(o)
		switch {
		case o.Namespace != c.plugin:
			err = fmt.Errorf("%q has the namespace %q", o.ID, o.Namespace)
		case err == nil && options[o.ID]:
			err = fmt.Errorf("%q is there twice", o.ID)
		}
		if err != nil {
			c.report("preamble option", err)
			continue
		}
		options[o.ID] = true
		c.set.PreambleOptions = append(c.set.PreambleOptions, o)
	}
}

type propertyID struct{ target, key string }

func (c *collector) properties(from []ast.PropertyDescriptor) []ast.PropertyDescriptor {
	seen := map[propertyID]bool{}
	var out []ast.PropertyDescriptor
	for _, d := range from {
		id := propertyID{d.Target, d.Key}
		err := ast.ValidateDescriptor(d)
		switch {
		case d.Namespace != c.plugin:
			err = fmt.Errorf("%q has the namespace %q", d.Key, d.Namespace)
		case err == nil && seen[id]:
			err = fmt.Errorf("the %s property %q is there twice", d.Target, d.Key)
		}
		if err != nil {
			c.report("property", err)
			continue
		}
		seen[id] = true
		out = append(out, d)
	}
	// One that is left out here may be the one that another needs, so this goes on until none is.
	for {
		n := len(out)
		out = slices.DeleteFunc(out, func(d ast.PropertyDescriptor) bool {
			if d.VisibleWhen == nil || seen[propertyID{d.Target, d.VisibleWhen.Key}] {
				return false
			}
			c.report("property", fmt.Errorf("%q: visibleWhen names %q, which is no %s property of the plugin", d.Key, d.VisibleWhen.Key, d.Target))
			delete(seen, propertyID{d.Target, d.Key})
			return true
		})
		if len(out) == n {
			return out
		}
	}
}

// BuildCatalog returns a solver catalog with the Core options and those of cs. It fails as a whole, as
// Catalog.Register does; what CollectContributions returns is never the reason.
func BuildCatalog(core []solver.PreambleOption, cs ContributionSet) (*solver.Catalog, error) {
	c := solver.NewCatalog()
	if err := c.Register(core...); err != nil {
		return nil, err
	}
	if err := c.Register(cs.PreambleOptions...); err != nil {
		return nil, err
	}
	return c, nil
}

// InspectorSchema returns the properties of the Inspector: those of core, and then those of cs. With
// plugin roles, the select of the block role also lists them, and one for the role of a semanticSpan
// follows the Core properties (D-27, D-30). core itself is not changed. ast.ValidateDescriptor refuses
// that one, as no plugin may add it: do not use it on the result.
func InspectorSchema(core []ast.PropertyDescriptor, cs ContributionSet) []ast.PropertyDescriptor {
	out := make([]ast.PropertyDescriptor, 0, len(core)+1+len(cs.Properties))
	roles := make([]ast.PropertyOption, len(cs.Roles))
	for i, r := range cs.Roles {
		// A role has no label of its own, and two plugins may use the same name.
		dot := strings.LastIndexByte(r, '.')
		roles[i] = ast.PropertyOption{Value: r, Label: fmt.Sprintf("%s (%s)", r[dot+1:], r[:max(dot, 0)])}
	}
	for _, d := range core {
		if d.Namespace == ast.NamespaceCore && d.Target == ast.TargetBlock && d.Key == ast.AttrRole {
			d.Options = slices.Concat(d.Options, roles)
		}
		out = append(out, d)
	}
	if len(roles) > 0 {
		out = append(out, ast.PropertyDescriptor{
			Key: ast.AttrRole, Namespace: ast.NamespaceCore, Target: ast.TargetSpan, Group: ast.GroupStructure,
			Label:       "Role",
			Description: "Role of the marked text, from a plugin.",
			Control:     ast.ControlSelect, DefaultValue: nil,
			Options: roles,
		})
	}
	return append(out, cs.Properties...)
}

// RoleCatalog is the ast.RoleCatalog of documents: the roles of the Core, and every role with the form
// of a plugin role, "<plugin id>.<name>". The plugin need not be active or installed: a document that
// uses its role must still be saved when the plugin is off (D-54). The Inspector offers only those of
// active plugins.
type RoleCatalog struct{}

func (RoleCatalog) IsBlockRole(r string) bool {
	return ast.CoreRoles{}.IsBlockRole(r) || isPluginRole(r)
}
func (RoleCatalog) IsSpanRole(r string) bool { return ast.CoreRoles{}.IsSpanRole(r) || isPluginRole(r) }

func isPluginRole(r string) bool {
	dot := strings.LastIndexByte(r, '.')
	return dot > 0 && namespace.ValidPluginID(r[:dot]) && namespace.ValidSegment(r[dot+1:])
}
