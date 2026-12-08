package update

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/inode64/glus/portage/atom"
	"github.com/inode64/glus/portage/vdb"
)

// includeReverseRebuilds reports consumers of the selected providers, including bindings left behind by an
// earlier update of a provider. It does not pull in unrelated upgrades or unrelated broken bindings.
func (c *Checker) includeReverseRebuilds(ctx context.Context, results []Result, withBdeps bool) ([]Result, error) {
	view := rebuildView{packages: c.projectedPackages(results), providers: selectedProviders(results)}
	seen := make(map[string]bool, len(results))

	for _, result := range results {
		seen[result.CP+":"+result.Slot] = true
	}

	for _, pkg := range c.installed {
		err := ctx.Err()
		if err != nil {
			return nil, fmt.Errorf("check reverse rebuilds: %w", err)
		}

		key := pkg.CPV.CP() + ":" + pkg.Slot.Main
		if seen[key] || !c.hasChangedProvider(pkg, view, withBdeps) {
			continue
		}

		result := c.checkSlot(pkg, nil, false)
		result.Unread = c.unread[result.CP]

		if result.Best == nil || result.Unread {
			continue
		}

		result.RebuildReasons = c.rebuildReasons(result, view, withBdeps)
		if len(result.RebuildReasons) == 0 {
			continue
		}

		if result.Status == StatusCurrent {
			result.Status = StatusRebuild
		}

		seen[key] = true

		results = append(results, c.label(result))
	}

	return results, nil
}

func selectedProviders(results []Result) map[string][]atom.Match {
	providers := make(map[string][]atom.Match, len(results))
	for _, result := range results {
		if result.Status.Pending() && result.Best != nil && !result.Unread {
			providers[result.CP] = append(providers[result.CP], result.Best.Match())
		} else if result.Installed != nil {
			providers[result.CP] = append(providers[result.CP], result.Installed.Match())
		}
	}

	return providers
}

// Filter using the VDB before reading ebuilds, so missing metadata of unrelated packages cannot make a targeted
// check incomplete. Broken dependency strings are relevant only when they mention a selected provider.
func (c *Checker) hasChangedProvider(pkg vdb.Package, view rebuildView, withBdeps bool) bool {
	problem := func(key string, err error) {
		if !withBdeps && buildDependency(key) {
			return
		}

		for cp := range view.providers {
			if strings.Contains(c.db.Var(pkg, key), cp) {
				c.Problems = append(c.Problems, pkg.CPV.String()+": "+key+": "+err.Error())

				return
			}
		}
	}
	for key, tree := range c.db.Dependencies(pkg, problem) {
		if !withBdeps && buildDependency(key) {
			continue
		}

		if slices.ContainsFunc(tree.Leaves(), func(text string) bool { return len(view.bindingProviders(text)) > 0 }) {
			return true
		}
	}

	return false
}
