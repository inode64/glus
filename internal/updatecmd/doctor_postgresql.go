package updatecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/inode64/glus/fsroot"
	"github.com/inode64/glus/internal/cli"
)

const (
	// postgresDir is where the servers of PostgreSQL have their sockets, on Gentoo as on Debian: postgresSocket and
	// the port.
	postgresDir    = "/run/postgresql"
	postgresSocket = ".s.PGSQL."
	psql           = "psql"
	// postgresLimit bounds the questions to a server, which may be stopping or out of connections.
	postgresLimit = 10 * time.Second
	// unrecorded is what sortedScript writes for a server that does not record what sorted its databases.
	unrecorded = "unrecorded"
	// sortedScript asks for the databases that PostgreSQL warns about: those whose text another version of the
	// library of their locale sorted, as a JSON object each. PostgreSQL 15 was the first to record it.
	sortedScript = `\set ON_ERROR_STOP on
SELECT current_setting('server_version_num')::int >= 150000 AS recorded \gset
\if :recorded
SELECT json_build_object('name', datname, 'provider', datlocprovider, 'sorted', datcollversion,
	'now', pg_database_collation_actual_version(oid), 'standby', pg_is_in_recovery())
FROM pg_database
WHERE datallowconn AND datcollversion <> pg_database_collation_actual_version(oid)
ORDER BY datname;
\else
\echo ` + unrecorded + `
\endif
`
)

// sortedDatabase is a database whose text another version of a library sorted.
type sortedDatabase struct {
	Name string `json:"name"`
	// Provider is "c" for the C library, "i" for ICU, or "b" for PostgreSQL itself, whose version does not change.
	Provider string `json:"provider"`
	Sorted   string `json:"sorted"`
	Now      string `json:"now"`
	Standby  bool   `json:"standby"`
}

// postgresql tells the databases of the PostgreSQL servers of this system whose text was sorted by another version of
// glibc or ICU than the one that the server runs with: a new version may sort some words otherwise, and an index in
// the old order then misses rows, or takes a duplicate. Building PostgreSQL again changes nothing.
func (d *doctor) postgresql(ctx context.Context) finding {
	const name = "postgresql"

	entries, err := d.root.ReadDir(postgresDir)
	if err != nil && !fsroot.Absent(err) {
		return unknown(name, err)
	}

	var items, silent []string

	servers, recorded := 0, 0

	for _, entry := range entries {
		port, isSocket := strings.CutPrefix(entry.Name(), postgresSocket)
		if !isSocket || entry.Type()&fs.ModeSocket == 0 {
			continue
		}

		servers++

		databases, records, err := d.sortedDatabases(ctx, entry, port)
		if err != nil {
			silent = append(silent, "port "+port+": "+err.Error())
		}

		if records {
			recorded++
		}

		for _, database := range databases {
			items = append(items, database.words(port))
		}
	}

	switch {
	case servers == 0:
		return found(name, stateSkipped, "no server has its socket in "+postgresDir, "", nil)
	case recorded+len(silent) == 0:
		return found(name, stateSkipped, "PostgreSQL before 15 does not record what sorted its databases", "", nil)
	}

	result := tally(name, "every database is sorted by the glibc or the ICU of its server",
		"database sorted by another version of its library", "databases sorted by another version of their library",
		"in each, REINDEX DATABASE name; ALTER DATABASE name REFRESH COLLATION VERSION", items)

	return unasked(result, silent)
}

// unasked is result when the servers of silent did not answer.
func unasked(result finding, silent []string) finding {
	if len(silent) == 0 {
		return result
	}

	words := "no answer from " + strings.Join(silent, ", ")
	if result.State != stateOK {
		result.Summary += "; " + words

		return result
	}

	hint := ""
	if os.Geteuid() != superuser {
		hint = asRoot
	}

	return found(result.Name, stateUnknown, words, hint, nil)
}

func (s sortedDatabase) words(port string) string {
	library := "glibc"
	if s.Provider != "c" {
		library = "ICU"
	}

	words := cli.Quote(s.Name) + " (port " + port + "): " + library + " " + s.Sorted + ", and " + s.Now + " now"
	if s.Standby {
		words += "; a standby, so do it on its primary"
	}

	return words
}

// sortedDatabases asks the server of socket, on port, for the databases that another version sorted, and tells
// whether the server records it.
func (d *doctor) sortedDatabases(ctx context.Context, socket fs.DirEntry, port string) ([]sortedDatabase, bool, error) {
	info, err := socket.Info()
	if err != nil {
		return nil, false, fmt.Errorf("%w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, postgresLimit)
	defer cancel()

	// The settings of the user for psql name other servers and databases.
	env := slices.DeleteFunc(slices.Clone(d.env), func(variable string) bool {
		return strings.HasPrefix(variable, "PG")
	})

	command, err := toolCommand(ctx, env, psql, "-XAtqw", "-h", d.root.Host(postgresDir), "-p", port, "-d", "postgres")
	if err != nil {
		return nil, false, err
	}

	command.Dir = "/"
	command.Stdin = strings.NewReader(sortedScript)
	command.SysProcAttr = asOwner(d.sys.owner(info))

	output, err := command.Output()
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", psql, err)
	}

	if strings.TrimSpace(string(output)) == unrecorded {
		return nil, false, nil
	}

	var databases []sortedDatabase

	for line := range strings.Lines(string(output)) {
		var database sortedDatabase

		err = json.Unmarshal([]byte(line), &database)
		if err != nil {
			return databases, true, fmt.Errorf("%s: %w", psql, err)
		}

		databases = append(databases, database)
	}

	return databases, true, nil
}

// asOwner runs a command of root as the user of uid and gid: PostgreSQL lets the account that runs a server into it
// by its socket, and not root.
func asOwner(uid, gid uint32) *syscall.SysProcAttr {
	attributes := new(syscall.SysProcAttr)
	if os.Geteuid() == superuser && uid != superuser {
		attributes.Credential = &syscall.Credential{Uid: uid, Gid: gid, Groups: nil, NoSetGroups: false}
	}

	return attributes
}
