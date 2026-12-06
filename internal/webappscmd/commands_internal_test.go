package webappscmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
	"github.com/inode64/glus/portage/vdb/vdbtest"
	"github.com/inode64/glus/webapps"
)

const (
	mariadbUpgrade = "mariadb-upgrade"
	mariadbSocket  = "/run/mysqld/mysqld.sock"
)

func TestCommandsRunAfterAnUpdate(t *testing.T) {
	t.Parallel()

	// A server that runs, and a host that only builds MariaDB, without one.
	dir := fixture(t)
	vdbtest.Install(t, dir, "dev-db/mariadb-11.8.10", "0")
	vdbtest.File(t, dir, mariadbSocket, "")

	builder := fixture(t)
	vdbtest.Install(t, builder, "dev-db/mariadb-11.8.10", "0")

	got := runFixture(t.Context(), t, builder, &fakeExecutor{status: nil, running: nil, ran: nil}, "mariadb")
	if len(got.ran) != 0 || got.status != cli.ExitOK {
		t.Errorf("without a server: status %d, ran %v", got.status, got.ran)
	}

	// Until the new server runs, mariadb-upgrade fails, and the next run tries again.
	failing := &fakeExecutor{status: map[string]int{mariadbUpgrade: 1}, running: nil, ran: nil}

	got = runFixture(t.Context(), t, dir, failing, "mariadb")
	if !slices.Equal(got.ran, []string{mariadbUpgrade}) || got.status != cli.ExitFound ||
		!strings.Contains(got.stdout, ">>> dev-db/mariadb-11.8.10: after its update\n") ||
		!strings.Contains(got.stdout, "failed: dev-db/mariadb-11.8.10: mariadb-upgrade exited with 1\n") {
		t.Fatalf("failing: status %d, ran %v\n%s", got.status, got.ran, got.stdout)
	}

	got = runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "mariadb")
	if !slices.Equal(got.ran, []string{mariadbUpgrade}) || got.status != cli.ExitOK ||
		!strings.Contains(got.stdout, "configured: dev-db/mariadb-11.8.10\n") {
		t.Fatalf("status %d, ran %v\n%s", got.status, got.ran, got.stdout)
	}

	root, err := fsroot.New(dir)
	if err != nil {
		t.Fatal(err)
	}

	state, err := webapps.Configured(root, "dev-db/mariadb")
	if err != nil || state != (webapps.State{Version: "11.8.10", Merge: 0}) {
		t.Errorf("state = %+v, %v", state, err)
	}

	got = runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "mariadb")
	if len(got.ran) != 0 {
		t.Errorf("once done, ran %v", got.ran)
	}

	got = runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "--check")
	if !strings.Contains(got.stdout, "dev-db/mariadb: commands: 1\n  dev-db/mariadb.yml\n") {
		t.Errorf("--check:\n%s", got.stdout)
	}
}

func TestPM2UpdatesItsDaemons(t *testing.T) {
	t.Parallel()

	dir := fixture(t)
	vdbtest.Install(t, dir, "sys-process/pm2-7.1.4", "0")

	got := runFixture(t.Context(), t, dir, &fakeExecutor{status: nil, running: nil, ran: nil}, "pm2")
	if !slices.Equal(got.ran, []string{
		`for s in /etc/init.d/pm2.*; do [ ! -e "$s" ] || ! "$s" --quiet status || "$s" update || exit; done`,
	}) ||
		!strings.Contains(got.stdout, "configured: sys-process/pm2-7.1.4\n") {
		t.Errorf("status %d, ran %v\n%s", got.status, got.ran, got.stdout)
	}
}

func TestWatchedMergesConfigureAgain(t *testing.T) {
	t.Parallel()

	const (
		redmine       = "emerge --config =www-apps/redmine-7.0.3"
		redmineConfig = "/var/lib/redmine/config/database.yml"
	)

	// Redmine runs here, and emerge --config ran for 7.0.3 after rack merged.
	dir := fixture(t)
	vdbtest.File(t, dir, redmineConfig, "")
	vdbtest.File(t, dir, "/var/db/pkg/dev-ruby/rack-3.1.3/COUNTER", "120\n")
	vdbtest.File(t, dir, webapps.StateDir+"/www-apps/redmine", "7.0.3\n120\n")

	none := func() *fakeExecutor { return &fakeExecutor{status: nil, running: nil, ran: nil} }

	got := runFixture(t.Context(), t, dir, none(), "redmine")
	if len(got.ran) != 0 {
		t.Fatalf("nothing merged since, yet ran %v", got.ran)
	}

	// A gem that merges after it runs it again, once.
	vdbtest.File(t, dir, "/var/db/pkg/dev-ruby/nokogiri-1.19.7/COUNTER", "305\n")

	got = runFixture(t.Context(), t, dir, none(), "redmine")
	if !slices.Equal(got.ran, []string{redmine}) ||
		!strings.Contains(got.stdout, "configured: www-apps/redmine-7.0.3\n") {
		t.Fatalf("status %d, ran %v\n%s", got.status, got.ran, got.stdout)
	}

	got = runFixture(t.Context(), t, dir, none(), "redmine")
	if len(got.ran) != 0 {
		t.Errorf("once configured, ran %v", got.ran)
	}

	got = runFixture(t.Context(), t, dir, none(), "--check")
	if !strings.Contains(got.stdout, "www-apps/redmine: emerge --config, watch: 1\n") {
		t.Errorf("--check:\n%s", got.stdout)
	}

	// A record without the merge, as glus wrote it before it watched other packages, counts as before them all.
	vdbtest.File(t, dir, webapps.StateDir+"/www-apps/redmine", "7.0.3\n")

	got = runFixture(t.Context(), t, dir, none(), "redmine")
	if !slices.Equal(got.ran, []string{redmine}) {
		t.Errorf("with an old record, ran %v", got.ran)
	}
}
