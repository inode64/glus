package mcpbridge

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestQueryRequestsExposeCLIQuestionsAndFilters(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

	for _, test := range []struct {
		raw   string
		flags []string
	}{
		{`{"question":"list"}`, []string{"list"}},
		{`{"question":"size"}`, []string{"size"}},
		{
			`{"question":"list","packages":"*electron* >=sys-apps/portage-3:0::gentoo"}`,
			[]string{"list", "--", "*electron*", ">=sys-apps/portage-3:0::gentoo"},
		},
		{`{"question":"size","target":"gcc"}`, []string{"size", "--", "gcc"}},
		{
			`{"question":"files","type":"obj,sym","packages":"gcc clang"}`,
			[]string{"--type=obj,sym", "files", "--", "gcc", "clang"},
		},
	} {
		request, err := ParseArguments(queryTool, json.RawMessage(test.raw), gentoo)
		if err != nil {
			t.Fatalf("%s: %v", test.raw, err)
		}

		command, err := request.Command(gentoo)

		want := append([]string{queryTool, jsonFlag}, test.flags...)
		if err != nil || !slices.Equal(command, want) {
			t.Fatalf("%s: %q, %v; want %q", test.raw, command, err, want)
		}
	}
}

func TestQueryRejectsInvalidCLIOptionsAndAuthority(t *testing.T) {
	t.Parallel()

	gentoo := gentooTree(t)

	for _, raw := range []string{
		`{"question":"list","type":"obj"}`, `{"question":"files","packages":"gcc","type":"unknown"}`,
		`{"question":"list","target":"gcc","packages":"clang"}`, `{"question":"list","target":"gcc clang"}`,
		`{"question":"list","packages":"gcc --root=/tmp"}`, `{"question":"list","root":"/tmp"}`,
		`{"question":"belongs","packages":"gcc"}`, `{"question":"uses"}`, `{"question":"size","packages":" "}`,
	} {
		_, err := ParseArguments(queryTool, json.RawMessage(raw), gentoo)
		if err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

// The wildcards of the shell are "?" and "[...]" too, which glus query takes for the packages of Debian.
func TestDebianPackagesTakeEveryWildcard(t *testing.T) {
	t.Parallel()

	debian := debianTree(t)

	for _, raw := range []string{
		`{"question":"list","packages":"libssl? linux-image-[67]*:amd64"}`, `{"question":"size","target":"passw?"}`,
	} {
		_, err := ParseArguments(queryTool, json.RawMessage(raw), debian)
		if err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}

	_, err := ParseArguments(
		queryTool,
		json.RawMessage(`{"question":"list","target":"sys-apps/portag?"}`),
		gentooTree(t),
	)
	if err == nil {
		t.Error("took a wildcard that no atom has")
	}
}
