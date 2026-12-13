package routers_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestEmployeeEmailConflictAndNames(t *testing.T) {
	f := newAccessFixture(t)
	admin := f.actors["ownADMIN"]
	body := `{"first_name":"New","last_name":"Worker","email":"new-worker@access.test","password":"Valid-test-password!","role":"EMPLOYEE"}`
	data := f.call(t, admin, "POST", "/api/users/", body, 201)
	var user struct{ ID uuid.UUID }
	if err := json.Unmarshal(data, &user); err != nil {
		t.Fatal(err)
	}
	conflict := f.call(t, admin, "POST", "/api/users/", body, 409)
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(conflict, &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "EMAIL_ALREADY_EXISTS" {
		t.Fatalf("unexpected conflict: %s", conflict)
	}
	path := "/api/users/" + user.ID.String() + "/"
	for _, input := range []string{`{"firstName":"  "}`, `{"firstName":"bad\u0000name"}`, `{"lastName":"bad\u0000name"}`, fmt.Sprintf(`{"firstName":%q}`, strings.Repeat("Я", 101)), fmt.Sprintf(`{"lastName":%q}`, strings.Repeat("Я", 101))} {
		f.call(t, admin, "PATCH", path, input, 400)
	}
	// The limit counts Unicode characters and trims surrounding whitespace.
	name := strings.Repeat("Я", 100)
	f.call(t, admin, "PATCH", path, fmt.Sprintf(`{"firstName":%q,"lastName":"  Иванов  "}`, "  "+name+"  "), 200)
	data = f.call(t, admin, "GET", path, "", 200)
	var saved struct{ First_Name, Last_Name string }
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.First_Name != name || saved.Last_Name != "Иванов" {
		t.Fatalf("names not normalized: %s", data)
	}
}

func TestPipelineListDescription(t *testing.T) {
	f := newAccessFixture(t)
	admin := f.actors["ownADMIN"]
	data := f.call(t, admin, "POST", "/api/pipelines/", `{"name":"Sales","description":"Company pipeline"}`, 201)
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/pipelines/", "/api/v1/pipelines/options/"} {
		data = f.call(t, f.actors["ownMANAGER"], "GET", path, "", 200)
		var list []struct {
			ID          uuid.UUID `json:"id"`
			Description *string   `json:"description"`
		}
		if err := json.Unmarshal(data, &list); err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 || list[0].ID != created.ID || list[0].Description == nil || *list[0].Description != "Company pipeline" {
			t.Fatalf("missing pipeline description: %s", data)
		}
	}
	f.call(t, admin, "PATCH", "/api/pipelines/"+created.ID.String()+"/", `{"description":""}`, 200)
	data = f.call(t, admin, "GET", "/api/pipelines/", "", 200)
	var list []map[string]any
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	value, present := list[0]["description"]
	if !present || value != nil {
		t.Fatalf("empty description must be null: %s", data)
	}
}
