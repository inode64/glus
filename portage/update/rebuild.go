package update

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
)

// rebuildView holds the selected installations and, for reverse dependencies, the providers whose changes matter.
type rebuildView struct {
	packages  map[string][]atom.Match
	providers map[string][]atom.Match
}

// projectedPackages replaces installed slots only when this check selects an installation. An update outside
// the targets must not cause a rebuild merely because a newer compiler or library is visible.
func (c *Checker) projectedPackages(results []Result) map[string][]atom.Match {
	packages := make(map[string][]atom.Match, len(c.byCP))
	for _, pkg := range c.installed {
		packages[pkg.CPV.CP()] = append(packages[pkg.CPV.CP()], pkg.Match())
	}

	for _, result := range results {
		if !result.Status.Pending() || result.Best == nil || result.Unread {
			continue
		}

		packages[result.CP] = slices.DeleteFunc(packages[result.CP], func(pkg atom.Match) bool {
			return pkg.Slot.Main == result.Best.Slot.Main
		})
		packages[result.CP] = append(packages[result.CP], result.Best.Match())
	}

	return packages
}

func (c *Checker) checkRebuilds(ctx context.Context, results []Result, opts Options) ([]Result, error) {
	if opts.IgnoreBuiltSlotOperatorDeps {
		return results, nil
	}

	err := c.markRebuilds(ctx, results, opts.WithBdeps)
	if err != nil {
		return nil, err
	}

	if opts.IncludeReverseRebuilds {
		return c.includeReverseRebuilds(ctx, results, opts.WithBdeps)
	}

	return results, nil
}

func (c *Checker) markRebuilds(ctx context.Context, results []Result, withBdeps bool) error {
	view := rebuildView{packages: c.projectedPackages(results), providers: nil}

	for index := range results {
		err := ctx.Err()
		if err != nil {
			return fmt.Errorf("check rebuilds: %w", err)
		}

		result := &results[index]
		if result.Status != StatusCurrent || result.Installed == nil || result.Best == nil || result.Unread {
			continue
		}

		result.RebuildReasons = c.rebuildReasons(*result, view, withBdeps)
		if len(result.RebuildReasons) > 0 {
			result.Status = StatusRebuild
		}
	}

	return nil
}

func (c *Checker) rebuildReasons(result Result, view rebuildView, withBdeps bool) []string {
	var reasons []string

	pkg := *result.Installed
	use := strings.Fields(c.db.Var(pkg, "USE"))
	problem := func(key string, err error) {
		message := pkg.CPV.String() + ": " + key + ": " + err.Error()
		if !slices.Contains(c.Problems, message) {
			c.Problems = append(c.Problems, message)
		}
	}

	for key, recorded := range c.db.Dependencies(pkg, problem) {
		if (!withBdeps && buildDependency(key)) || !slices.ContainsFunc(recorded.Leaves(), builtSubSlot) {
			continue
		}

		current, err := atom.ParseDepString(result.Best.Dependencies[key])
		if err != nil {
			problem(key+" of ebuild", err)

			continue
		}

		current = current.Reduce(func(flag string) bool { return slices.Contains(use, flag) })
		reasons = append(reasons, view.changedBindings(recorded, current)...)
	}

	slices.Sort(reasons)

	return slices.Compact(reasons)
}

// A satisfied alternative keeps an any-of group valid. Only an explicit recorded := binding can request a
// rebuild; an ordinary version dependency, a blocker or a missing provider needs dependency resolution instead.
func (v rebuildView) changedBindings(recorded, current atom.Node) []string {
	if recorded.AnyOf && satisfiedBy(recorded, v.packages) {
		return nil
	}

	if recorded.Leaf != "" {
		return v.changedBinding(recorded.Leaf, current)
	}

	var reasons []string
	for _, child := range recorded.Children {
		reasons = append(reasons, v.changedBindings(child, current)...)
	}

	return reasons
}

func (v rebuildView) changedBinding(text string, current atom.Node) []string {
	for _, provider := range v.bindingProviders(text) {
		if subscribesTo(current, provider) {
			return []string{text + " -> " + provider.CPV.String() + ":" + provider.Slot.String()}
		}
	}

	return nil
}

func (v rebuildView) bindingProviders(text string) []atom.Match {
	if !builtSubSlot(text) {
		return nil
	}

	dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
	if err != nil || dep.Blocker || slices.ContainsFunc(v.packages[dep.CP()], dep.Matches) {
		return nil
	}

	dep.SubSlot = ""

	var providers []atom.Match
	for _, provider := range v.packages[dep.CP()] {
		if dep.Matches(provider) && (v.providers == nil || slices.Contains(v.providers[dep.CP()], provider)) {
			providers = append(providers, provider)
		}
	}

	return providers
}

// The current ebuild must still subscribe: an eclass may have dropped the compiler dependency or its := operator
// since the installed package was built.
func subscribesTo(node atom.Node, provider atom.Match) bool {
	for _, text := range node.Leaves() {
		plain, _, _ := strings.Cut(text, "[")
		plain, _, _ = strings.Cut(plain, "::")

		if !strings.HasSuffix(plain, "=") {
			continue
		}

		dep, err := atom.ParseDep(text, atom.DepOptions{Wildcards: false, Blockers: true})
		if err == nil && !dep.Blocker && dep.Matches(provider) {
			return true
		}
	}

	return false
}

func satisfiedBy(node atom.Node, packages map[string][]atom.Match) bool {
	if node.Leaf != "" {
		dep, err := atom.ParseDep(node.Leaf, atom.DepOptions{Wildcards: false, Blockers: true})
		if err != nil {
			return false
		}

		return slices.ContainsFunc(packages[dep.CP()], dep.Matches) != dep.Blocker
	}

	for _, child := range node.Children {
		if satisfiedBy(child, packages) == node.AnyOf {
			return node.AnyOf
		}
	}

	return !node.AnyOf
}
