package webapps_test

import (
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/fakeprogram"
	"github.com/inode64/glus/portage/vdb/vdbtest"
	"github.com/inode64/glus/webapps"
)

const (
	v33          = "33.0.5"
	v35          = "35.0.1"
	nextcloud    = "nextcloud"
	nextcloudPkg = "www-apps/nextcloud"
	nextcloudYML = "www-apps/nextcloud.yml"
	copyDir      = "/var/www/cloud/htdocs"
	// redmineVersion is the version of Redmine that the database records.
	redmineVersion = "6.0.11"
	// outside tells why a path is no file of the copy.
	outside = "relative to its directory"
)

func mapFile(content string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(content), Mode: 0, ModTime: time.Time{}, Sys: nil}
}

func tree(t *testing.T, files map[string]string) (string, *fsroot.Root) {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		vdbtest.File(t, dir, name, content)
	}

	root := vdbtest.Root(t, dir)

	return dir, root
}

func TestShippedDefinitionsLoad(t *testing.T) {
	t.Parallel()

	definitions, err := webapps.Load(webapps.LoadOptions{Defaults: nil, ConfigDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	index := slices.IndexFunc(definitions, func(d webapps.Definition) bool { return d.Package == nextcloudPkg })
	if index < 0 {
		t.Fatalf("no definition of %s in %v", nextcloudPkg, definitions)
	}

	if got := definitions[index]; got.Step != webapps.StepMajor || got.RunAsOwnerOf != "config/config.php" ||
		got.Name() != nextcloud || !slices.Equal(got.Files, []string{nextcloudYML}) || got.Updates() {
		t.Errorf("nextcloud = %+v", got)
	}

	index = slices.IndexFunc(definitions, func(d webapps.Definition) bool { return d.Package == "www-apps/redmine" })
	if index < 0 || !definitions[index].Config || !slices.Equal(definitions[index].Watch, []string{"dev-ruby/*"}) {
		t.Errorf("redmine = %+v", definitions)
	}

	index = slices.IndexFunc(definitions, func(d webapps.Definition) bool { return d.Package == "dev-db/mariadb" })
	if index < 0 || !slices.Equal(definitions[index].Commands, []string{"mariadb-upgrade"}) ||
		definitions[index].Config || definitions[index].IfExists != "/run/mysqld/mysqld.sock" {
		t.Errorf("mariadb = %+v", definitions)
	}
}

func TestShippedCommands(t *testing.T) {
	t.Parallel()

	definitions, err := webapps.Load(webapps.LoadOptions{Defaults: nil, ConfigDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []struct {
		pkg, command, ifExists string
		services               []string
	}{
		{"app-backup/bareos", "su postgres -c /usr/libexec/bareos/update_bareos_tables", "", []string{"bareos-dir"}},
		{"net-misc/rabbitmq-server", "rabbitmqctl --quiet enable_feature_flag all", "/run/rabbitmq.pid", nil},
		{"mail-filter/spamassassin", "sa-update || [ $? -eq 1 ]", "", []string{"spamd", "spamassassin"}},
		{
			"net-misc/openvswitch", "s=/usr/share/openvswitch/vswitch.ovsschema; ovsdb-client needs-conversion $s | " +
				"grep -q no || ovsdb-client convert $s", "/run/openvswitch/db.sock", nil,
		},
	} {
		index := slices.IndexFunc(definitions, func(d webapps.Definition) bool { return d.Package == want.pkg })
		if index < 0 {
			t.Errorf("no definition of %s", want.pkg)

			continue
		}

		got := definitions[index]
		if !slices.Equal(got.Commands, []string{want.command}) || got.Config || got.IfExists != want.ifExists ||
			!slices.Equal(got.Services, want.services) {
			t.Errorf("%s = %+v", want.pkg, got)
		}
	}
}

// occ upgrade exits with 2 when nothing needs an upgrade and the maintenance mode is on, which the definition turned
// on: a revision of the package would leave the site in maintenance, in every run.
func TestNextcloudWithNothingToUpgradeIsNoFailure(t *testing.T) {
	t.Parallel()

	definitions, err := webapps.Load(webapps.LoadOptions{Defaults: nil, ConfigDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	index := slices.IndexFunc(definitions, func(d webapps.Definition) bool { return d.Package == nextcloudPkg })
	if index < 0 || len(definitions[index].After) == 0 {
		t.Fatalf("no commands of %s after the upgrade", nextcloudPkg)
	}

	for status, want := range map[string]bool{"0": true, "2": true, "1": false, "5": false} {
		dir := t.TempDir()
		fakeprogram.Write(t, dir, "php", "exit "+status)

		upgrade := exec.CommandContext(t.Context(), "/bin/sh")
		upgrade.Env, upgrade.Stdin = []string{"PATH=" + dir}, strings.NewReader(definitions[index].After[0])

		if got := upgrade.Run() == nil; got != want {
			t.Errorf(
				"occ upgrade that exits with %s: %q succeeds %t, want %t",
				status,
				definitions[index].After[0],
				got,
				want,
			)
		}
	}
}

func TestLocalDefinitionsAddToTheShippedOnes(t *testing.T) {
	t.Parallel()

	shipped := fstest.MapFS{
		nextcloudYML: mapFile("step: major\nconfig: true\nbefore:\n  - one\nafter:\n  - two\n"),
		"README.md":  mapFile("not a definition\n"),
	}
	local := t.TempDir()
	vdbtest.File(t, local, nextcloudYML,
		"step: any\nconfig: false\nafter:\n  - three\nservices:\n  - cron\ncommands:\n  - four\n")
	vdbtest.File(t, local, "www-apps/other.yml", "# only webapp-config\n")

	definitions, err := webapps.Load(webapps.LoadOptions{Defaults: shipped, ConfigDir: local})
	if err != nil {
		t.Fatal(err)
	}

	if len(definitions) != 2 || definitions[0].Package != nextcloudPkg || definitions[1].Package != "www-apps/other" {
		t.Fatalf("definitions = %+v", definitions)
	}

	got := definitions[0]
	if got.Step != webapps.StepAny || got.Config || !slices.Equal(got.Before, []string{"one"}) ||
		!slices.Equal(got.After, []string{"two", "three"}) || !slices.Equal(got.Services, []string{"cron"}) ||
		!slices.Equal(got.Commands, []string{"four"}) || !got.Updates() ||
		!slices.Equal(got.Files, []string{nextcloudYML, filepath.Join(local, nextcloudYML)}) {
		t.Errorf("merged = %+v", got)
	}
}

func TestMissingConfigDirIsNoError(t *testing.T) {
	t.Parallel()

	_, err := webapps.Load(webapps.LoadOptions{Defaults: fstest.MapFS{}, ConfigDir: "/nonexistent/webapps.d"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDefinitionsRejected(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct{ file, text, want string }{
		"top level":       {"nextcloud.yml", "", "name it category/package.yml"},
		"too deep":        {"www-apps/x/nextcloud.yml", "", "name it category/package.yml"},
		"unknown key":     {nextcloudYML, "steps: major\n", `unknown key "steps"`},
		"step":            {nextcloudYML, "step: minor\n", "step takes major or any"},
		"absolute owner":  {nextcloudYML, "run_as_owner_of: /etc/passwd\n", outside},
		"outside owner":   {nextcloudYML, "run_as_owner_of: ../x\n", outside},
		"parent":          {nextcloudYML, "run_as_owner_of: ..\n", outside},
		"relative exists": {nextcloudYML, "if_exists: etc/x\n", "an absolute path"},
		"relative path":   {nextcloudYML, "path: usr/lib64/php8.4/bin\n", "path takes an absolute path"},
		"config":          {nextcloudYML, "config: yes\n", "config takes true or false"},
		"list as value":   {nextcloudYML, "after: occ upgrade\n", "list the after below it"},
		"commands value":  {nextcloudYML, "commands: occ upgrade\n", "list the commands below it"},
		"watch category":  {nextcloudYML, "watch:\n  - dev-ruby\n", `"dev-ruby" is not a package`},
		"watch pattern":   {nextcloudYML, "watch:\n  - dev-ruby/[\n", `"dev-ruby/[" is not a package`},
		"watch too deep":  {nextcloudYML, "watch:\n  - dev-ruby/x/y\n", `"dev-ruby/x/y" is not a package`},
		"scalar as list":  {nextcloudYML, "step:\n  - major\n", "step takes one value"},
		"service":         {nextcloudYML, "services:\n  - ../x\n", `"../x" is not the name of a service`},
		"empty command":   {nextcloudYML, "before:\n  - ''\n", "an empty item"},
		"not yaml":        {nextcloudYML, "after: [one\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			shipped := fstest.MapFS{test.file: mapFile(test.text)}

			_, err := webapps.Load(webapps.LoadOptions{Defaults: shipped, ConfigDir: t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}

			if test.want != "" && !errors.Is(err, webapps.ErrDefinition) {
				t.Errorf("error %v is not ErrDefinition", err)
			}
		})
	}
}

func webappFile(app, version string) string {
	return "WEB_PN=\"" + app + "\"\nWEB_PVR=\"" + version + "\"\nWEB_INSTALLEDFOR=\"0:0\"\n" +
		"WEB_HOSTNAME=\"cloud\"\nWEB_INSTALLDIR=\"/\"\n"
}

func TestInstalls(t *testing.T) {
	t.Parallel()

	_, root := tree(t, map[string]string{
		webapps.DatabaseDir + "/.keep_app-admin_webapp-config-0": "",
		webapps.DatabaseDir + "/nextcloud/31.0.9/installs":       "1 0 0 " + copyDir + "\n\n1 0 0 /var/www/gone\n",
		webapps.DatabaseDir + "/owncloud/10.5.0/installs":        "1 0 0 " + copyDir + "\n",
		webapps.DatabaseDir + "/roundcube/1.6.14/installs":       "1 0 0 /var/www/mail/htdocs\nbroken\n",
		copyDir + "/.webapp":                                         webappFile(nextcloud, "31.0.9"),
		"/var/www/mail/htdocs/index.php":                             "",
		webapps.DatabaseDir + "/roundcube/1.6.14/.keep_not_a_dir":    "",
		webapps.DatabaseDir + "/nextcloud/31.0.9/installs.unrelated": "",
	})

	installs, err := webapps.Installs(root)
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, 0, len(installs))
	for _, install := range installs {
		got = append(got, install.String()+": "+install.Host+" "+install.InstallDir+" "+install.Owner+" / "+
			install.Stale)
	}

	want := []string{
		"nextcloud 31.0.9 in /var/www/cloud/htdocs: cloud / 0:0 / ",
		"nextcloud 31.0.9 in /var/www/gone:    / the directory is gone",
		"owncloud 10.5.0 in /var/www/cloud/htdocs:    / the directory holds nextcloud 31.0.9",
		"roundcube 1.6.14 in /var/www/mail/htdocs:    / the directory has no .webapp",
	}
	if !slices.Equal(got, want) {
		t.Errorf("installs =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestNoDatabaseNoInstalls(t *testing.T) {
	t.Parallel()

	_, root := tree(t, nil)

	installs, err := webapps.Installs(root)
	if err != nil || installs != nil {
		t.Fatalf("installs = %v, %v", installs, err)
	}
}

func TestAvailableIsSortedByVersion(t *testing.T) {
	t.Parallel()

	dir, root := tree(t, map[string]string{webapps.SharedDir + "/nextcloud/notes.txt": ""})
	for _, version := range []string{"33.0.10", "33.0.9", "32.0.6-r1", "not-a-version"} {
		vdbtest.Dir(t, dir, webapps.SharedDir+"/nextcloud/"+version)
	}

	got, err := webapps.Available(root, nextcloud)
	if err != nil || !slices.Equal(got, []string{"32.0.6-r1", "33.0.9", "33.0.10"}) {
		t.Errorf("available = %v, %v", got, err)
	}

	got, err = webapps.Available(root, "none")
	if err != nil || got != nil {
		t.Errorf("available of none = %v, %v", got, err)
	}
}

func TestPath(t *testing.T) {
	t.Parallel()

	const v31 = "31.0.2"

	available := []string{"30.0.1", v31, "32.0.6", "33.0.3", v33, v35}

	for name, test := range map[string]struct {
		current, step, blocked string
		want                   []string
	}{
		"up to date":        {v35, webapps.StepMajor, "", nil},
		"newest at once":    {v31, "", "", []string{v35}},
		"any":               {"30.0.1", webapps.StepAny, "", []string{v35}},
		"one major at once": {"31.0.0", webapps.StepMajor, v35, []string{v31, "32.0.6", v33}},
		"within a major":    {"33.0.3", webapps.StepMajor, v35, []string{v33}},
		"held":              {v33, webapps.StepMajor, v35, nil},
		"next major newest": {"34.0.0", webapps.StepMajor, "", []string{v35}},
	} {
		got, blocked := webapps.Path(test.current, available, test.step)
		if !slices.Equal(got, test.want) || blocked != test.blocked {
			t.Errorf("%s: path = %v, %q; want %v, %q", name, got, blocked, test.want, test.blocked)
		}
	}

	if next := webapps.NextMajor("31.0.9"); next != 32 {
		t.Errorf("next major = %d", next)
	}
}

func TestPendingConfig(t *testing.T) {
	t.Parallel()

	_, root := tree(t, map[string]string{
		webapps.SharedDir + "/roundcube/1.6.22/config-files":     "htdocs/config/defaults.inc.php\nhtdocs/\nother/x\n",
		"/var/www/mail/htdocs/config/defaults.inc.php":           "",
		"/var/www/mail/htdocs/config/._cfg0000_defaults.inc.php": "",
		"/var/www/mail/htdocs/config/._cfg0001_defaults.inc.php": "",
		"/var/www/mail/htdocs/config/._cfgXXXX_defaults.inc.php": "",
		"/var/www/mail/htdocs/config/._cfg0000_other.php":        "",
	})

	install := webapps.Install{
		App: "roundcube", Version: "1.6.14", Dir: "/var/www/mail/htdocs", Host: "",
		InstallDir: "", Owner: "", Stale: "", Unread: nil,
	}

	got := install.PendingConfig(root, "1.6.22")
	want := []string{
		"/var/www/mail/htdocs/config/._cfg0000_defaults.inc.php",
		"/var/www/mail/htdocs/config/._cfg0001_defaults.inc.php",
	}

	if !slices.Equal(got, want) {
		t.Errorf("pending = %v", got)
	}

	if got := install.PendingConfig(root, "9.9"); got != nil {
		t.Errorf("pending without a list = %v", got)
	}
}

func TestInstalledAndConfigured(t *testing.T) {
	t.Parallel()

	dir, root := tree(t, map[string]string{"/var/db/pkg/www-apps/redmine-7.0.3/SLOT": "0\n"})
	vdbtest.Install(t, dir, "www-apps/redmine-6.0.11", "0")
	vdbtest.Install(t, dir, "www-apps/redmine-plugins-9.0", "0")
	vdbtest.Dir(t, dir, "/var/db/pkg/www-apps/-MERGING-redmine-8.0")

	installed, err := webapps.Installed(root, "www-apps/redmine")
	if err != nil || installed != redmineVersion {
		t.Errorf("installed = %q, %v; a package without CONTENTS is being merged", installed, err)
	}

	installed, err = webapps.Installed(root, "dev-db/none")
	if err != nil || installed != "" {
		t.Errorf("installed none = %q, %v", installed, err)
	}

	configured, err := webapps.Configured(root, "www-apps/redmine")
	if err != nil || configured != (webapps.State{Version: "", Merge: 0}) {
		t.Fatalf("configured before = %+v, %v", configured, err)
	}

	for _, state := range []webapps.State{{Version: redmineVersion, Merge: 0}, {Version: redmineVersion, Merge: 42}} {
		err = webapps.MarkConfigured(root, "www-apps/redmine", state)
		if err != nil {
			t.Fatal(err)
		}

		configured, err = webapps.Configured(root, "www-apps/redmine")
		if err != nil || configured != state {
			t.Errorf("configured after = %+v, %v; want %+v", configured, err, state)
		}
	}
}

func TestLastMerge(t *testing.T) {
	t.Parallel()

	dir, root := tree(t, map[string]string{
		"/var/db/pkg/dev-ruby/rack-3.1.3/COUNTER":      "120\n",
		"/var/db/pkg/dev-ruby/nokogiri-1.19.7/COUNTER": "305\n",
		"/var/db/pkg/dev-ruby/-MERGING-rails-8.1.3/x":  "",
		"/var/db/pkg/dev-lang/ruby-3.4.7/COUNTER":      "900\n",
		"/var/db/pkg/dev-ruby/broken-1/COUNTER":        "none\n",
	})
	vdbtest.Install(t, dir, "dev-ruby/without-counter-1", "0")

	for _, test := range []struct {
		patterns []string
		want     int64
	}{
		{nil, 0},
		{[]string{"dev-ruby/*"}, 305},
		{[]string{"dev-ruby/rack"}, 120},
		{[]string{"dev-ruby/rack", "dev-lang/ruby"}, 900},
		{[]string{"www-apps/*"}, 0},
	} {
		last, err := webapps.LastMerge(root, test.patterns)
		if err != nil || last != test.want {
			t.Errorf("LastMerge(%q) = %d, %v; want %d", test.patterns, last, err, test.want)
		}
	}
}

func TestServicesAndInit(t *testing.T) {
	t.Parallel()

	_, openrc := tree(t, map[string]string{"/etc/runlevels/default/listmonk": ""})
	if init := webapps.InitSystem(openrc); init != webapps.OpenRC {
		t.Errorf("init = %s", init)
	}

	if !webapps.Enabled(openrc, webapps.OpenRC, "listmonk") || webapps.Enabled(openrc, webapps.OpenRC, "other") {
		t.Error("OpenRC enables listmonk only")
	}

	dir, systemd := tree(t, map[string]string{
		"/etc/systemd/system/multi-user.target.wants/listmonk.service": "",
		"/etc/systemd/system/web.target.requires/paperless.service":    "",
		"/etc/systemd/system/other.service":                            "",
	})
	vdbtest.Dir(t, dir, "/run/systemd/system")

	if init := webapps.InitSystem(systemd); init != webapps.Systemd {
		t.Errorf("init = %s", init)
	}

	if !webapps.Enabled(systemd, webapps.Systemd, "listmonk") || webapps.Enabled(systemd, webapps.Systemd, "other") {
		t.Error("systemd enables listmonk only")
	}

	if !webapps.Enabled(systemd, webapps.Systemd, "paperless") {
		t.Error("a unit that another one requires is not enabled")
	}

	if !webapps.Exists(systemd, "/etc/systemd/system/other.service") || webapps.Exists(systemd, "/nonexistent") {
		t.Error("Exists")
	}
}
