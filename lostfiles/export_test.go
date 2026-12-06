package lostfiles

import "context"

// ShowUnits makes s read the properties of systemd units from show, as it reads them from systemctl when the tree
// is the running system.
func ShowUnits(s *Scanner, show func(ctx context.Context, unit string) (map[string]string, error)) {
	s.showUnit = show
}
