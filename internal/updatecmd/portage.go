package updatecmd

import (
	"io"

	"github.com/inode64/glus/fsroot"
	portageconfig "github.com/inode64/glus/portage/config"
)

func buildEnvironment(dir string, env []string) (map[string]string, error) {
	vars := variables(env)

	root, err := fsroot.New(dir)
	if err != nil {
		return nil, err
	}

	return portageconfig.Environment(root, vars)
}

// portageVars reads current configuration each time: updates can replace make.globals or the profile.
func portageVars(dir string, env []string) map[string]string {
	values, err := buildEnvironment(dir, env)
	if err != nil {
		return nil
	}

	return values
}

// portageVar retains envvar's status for unset variables without starting Python.
func (j *job) portageVar(name string, stderr io.Writer) (string, int) {
	values, err := buildEnvironment(j.sys.root, j.run.env)
	if err != nil {
		say(stderr, "glus: "+err.Error()+"\n")

		return "", refused
	}

	value, found := values[name]
	if !found {
		return "", refused
	}

	return value, 0
}
