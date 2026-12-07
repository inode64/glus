package mcpbridge

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/inode64/glus/internal/fakeprogram"
)

func TestCallPreservesStructuredNumbers(t *testing.T) {
	t.Parallel()

	for _, number := range []string{"9007199254740993", "1e400"} {
		t.Run(number, func(t *testing.T) {
			t.Parallel()

			payload := fmt.Sprintf(`{"data":{"value":%s},"exit_code":0,"truncated":false}`, number)
			binary := fakeprogram.Write(t, t.TempDir(), "glus", "cat >/dev/null\nprintf '%s\\n' '"+payload+"'")

			result, err := Call(
				t.Context(),
				Request{Tool: statusTool, Arguments: nil, Client: ""},
				testPolicy(),
				binary,
				false,
			)
			if err != nil {
				t.Fatal(err)
			}

			encoded, err := json.Marshal(result.Data)
			if err != nil || string(encoded) != `{"value":`+number+`}` {
				t.Fatalf("structured number changed: %s, %v", encoded, err)
			}
		})
	}
}

func TestCallRejectsInvalidHelperReplies(t *testing.T) {
	t.Parallel()

	for _, payload := range []string{nullJSON, `"text"`, `{ "exit_code":0 } {}`, `{"unknown":true}`} {
		binary := fakeprogram.Write(t, t.TempDir(), "glus", "cat >/dev/null\nprintf '%s\\n' '"+payload+"'")

		_, err := Call(t.Context(), Request{Tool: statusTool, Arguments: nil, Client: ""}, testPolicy(), binary, false)
		if err == nil {
			t.Errorf("accepted an invalid helper reply: %s", payload)
		}
	}
}

func TestCallAllowsRepliesLargerThanRequests(t *testing.T) {
	t.Parallel()

	message := strings.Repeat("x", MaxRequest+1)
	payload := `{"text":"` + message + `","exit_code":0,"truncated":false}`
	binary := fakeprogram.Write(t, t.TempDir(), "glus", "cat >/dev/null\nprintf '%s\\n' '"+payload+"'")

	result, err := Call(t.Context(), Request{Tool: statusTool, Arguments: nil, Client: ""}, testPolicy(), binary, false)
	if err != nil || result.Text != message {
		t.Fatalf("reply within the output limit was rejected: %v", err)
	}
}
