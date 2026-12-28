package crontab_test

import (
	"slices"
	"testing"

	"github.com/inode64/glus/internal/crontab"
	"github.com/inode64/glus/portage/vdb/vdbtest"
)

// incomplete tells whether the job lacks its command or a time to run.
func incomplete(job crontab.Job) bool {
	schedule := job.Schedule

	return job.Command == "" || job.Delay < 0 || !schedule.Boot && schedule.Every <= 0 &&
		(schedule.Times == nil || len(schedule.Times.Calendars()) == 0)
}

// FuzzRead reads tables that a user may write with anything: none stops glus, and each job has a time to run.
func FuzzRead(f *testing.F) {
	for _, table := range []string{
		"MAILTO=root\n*/10 1-5 * jan mon root /bin/true%a\\%b\n", "@daily root -n x\n", "0 0 * * * ID=a AFTER=b/1h x\n",
		"!mail(false),serial\n&bootrun,lavg(1,2,3) 0 22-3~1 * * * x\n@first(5) 1d2h x \\\n y\n%daily * 3-5 x\n",
	} {
		f.Add(table)
	}

	f.Fuzz(func(t *testing.T, table string) {
		dir := t.TempDir()
		vdbtest.File(t, dir, "/etc/passwd", "root:x:0:0::/root:/bin/sh\n")
		vdbtest.File(t, dir, crontab.Dir+"/table", table)
		vdbtest.File(t, dir, rootTable, table)

		for _, name := range crontab.Names() {
			jobs, _, err := crontab.Read(vdbtest.Root(t, dir), name)
			if err != nil {
				t.Fatal(err)
			}

			if slices.ContainsFunc(jobs, incomplete) {
				t.Errorf("%s: %q = %+v", name, table, jobs)
			}
		}
	})
}
