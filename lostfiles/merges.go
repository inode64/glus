package lostfiles

import (
	"context"
	"slices"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/portage/vdb"
)

// HintInterruptedMerge marks the directory where Portage recorded a merge that stopped. Portage reads it for
// nothing, and removes it only when it merges that version again.
const HintInterruptedMerge = "interrupted_merge"

// leftMerges are the directories of the merges that stopped, which a scan reports.
func (s *Scanner) leftMerges(ctx context.Context) ([]vdb.Merge, error) {
	if s.portage == nil {
		return nil, nil
	}

	merges, err := s.portage.Merges(ctx)
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(merges, func(merge vdb.Merge) bool { return !merge.Interrupted }), nil
}

// leftMerge is the merge that stopped whose directory is name, or nil.
func (s *Scanner) leftMerge(ctx context.Context, name string) (*vdb.Merge, error) {
	var (
		merge vdb.Merge
		found bool
		err   error
	)

	if s.portage != nil {
		merge, found, err = s.portage.MergeAt(ctx, name)
	}

	if err != nil || !found || !merge.Interrupted {
		return nil, err
	}

	return &merge, nil
}

// reportMerges reports the directories of the merges that run left at dir or below it, which a rule or a policy
// hides as the package database: they are Portage's, but nothing removes them.
func (s *Scanner) reportMerges(ctx context.Context, run *scan, dir string) error {
	for _, merge := range run.merges {
		if !fsroot.Within(merge.Dir, dir) {
			continue
		}

		info, err := s.cfg.Root.Lstat(merge.Dir)
		if err != nil {
			err = run.fail(merge.Dir, err)
		} else {
			event := lostEvent(merge.Dir, info, TypeDir, append(s.hints(merge.Dir, info), HintInterruptedMerge))
			if s.cfg.DirSizes {
				event.Dir = s.summarize(ctx, merge.Dir)
			}

			err = run.lost(event)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// isLeftMerge tells whether name is the directory of a merge that run left.
func (r *scan) isLeftMerge(name string) bool {
	return slices.ContainsFunc(r.merges, func(merge vdb.Merge) bool { return merge.Dir == name })
}
