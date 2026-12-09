package mcpbridge

import (
	"cmp"
	"fmt"
	"path/filepath"

	"github.com/inode64/glus/internal/querycmd"
)

const typeParam = "type"

func queryDefinition() Definition {
	return Definition{
		Name: queryTool, Description: "List installed packages or query ownership, dependencies, files, sizes and USE.",
		Parameters: map[string][]string{
			questionParam: {belongsQuestion, "depends", "files", "list", "size", "uses"},
			targetParam:   nil, packagesParam: nil, typeParam: nil,
		},
		Required: []string{questionParam}, Level: LevelRead,
		Descriptions: map[string]string{
			questionParam: "Same questions as glus query. list and size select every installed package without a filter.",
			targetParam:   "An absolute path for belongs, or one package atom. Cannot combine with packages.",
			packagesParam: "Package atoms separated by spaces; supports globs, versions, slots and repositories.",
			typeParam:     "For files only: comma-separated dir,obj,sym,dev,fif, as CLI --type.",
		},
	}
}

func queryCommand(args map[string]string) ([]string, error) {
	targets, err := queryTargets(args)
	if err != nil {
		return nil, err
	}

	command := []string{queryTool, jsonFlag}
	if value := args[typeParam]; value != "" {
		command = append(command, "--type="+value)
	}

	command = append(command, args[questionParam])
	if len(targets) > 0 {
		command = append(command, "--")
		command = append(command, targets...)
	}

	err = querycmd.Validate(command[1:])
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRequest, err)
	}

	return command, nil
}

func queryTargets(args map[string]string) ([]string, error) {
	target, packages := args[targetParam], args[packagesParam]
	if target != "" && packages != "" {
		return nil, fmt.Errorf("%w: use target or packages, not both", errRequest)
	}

	if args[questionParam] == belongsQuestion {
		if packages != "" || !filepath.IsAbs(target) {
			return nil, fmt.Errorf("%w: belongs needs one absolute target path", errRequest)
		}

		return []string{target}, nil
	}

	if target != "" && !packageReference.MatchString(target) {
		return nil, fmt.Errorf("%w: target must be one package atom", errRequest)
	}

	return packageArguments(cmp.Or(packages, target))
}
