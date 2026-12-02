package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/boarding-party/boardingparty/internal/project"
)

func TestNextAssignmentNeverCarriesTheOwnersPassword(t *testing.T) {
	_, st, srv, run := setup(t)
	p, err := st.RawProject()
	if err != nil {
		t.Fatal(err)
	}
	p.Logins = []project.Login{{Kind: "admin", Username: "ops@x.test", Password: "s3cret-owner-pw"}}
	p.Roles[0].Personas[0].Login = "admin"
	if err := st.PutProject(p); err != nil {
		t.Fatal(err)
	}
	text, isErr := call(t, connect(t, srv, run.Token), "next_assignment", nil)
	if isErr {
		t.Fatal(text)
	}
	if strings.Contains(text, "s3cret-owner-pw") {
		t.Fatalf("assignment holds the owner's password: %s", text)
	}
	var got struct {
		Persona struct {
			Identity map[string]string `json:"identity"`
		} `json:"persona"`
	}
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	if got.Persona.Identity["username"] != "ops@x.test" || got.Persona.Identity["password"] != project.LoginSecret {
		t.Fatalf("identity: %v", got.Persona.Identity)
	}
}
