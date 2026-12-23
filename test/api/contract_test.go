// Package api checks api/openapi.yaml, angband-api's contract (plans/phase-8-api-and-web.md): that it is valid
// OpenAPI, and that it keeps the rules the plan sets for it.
package api

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

const specPath = "../../api/openapi.yaml"

func load(t *testing.T) *openapi3.T {
	t.Helper()
	l := openapi3.NewLoader()
	doc, err := l.LoadFromFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("%s isn't valid OpenAPI: %v", specPath, err)
	}
	return doc
}

func TestSpecIsValid(t *testing.T) {
	doc := load(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.0.") {
		t.Errorf("openapi %s: keep 3.0.x, what oapi-codegen generates from", doc.OpenAPI)
	}
}

// No Kubernetes concept in the contract (decision 3): clients know Angband's vocabulary only. The words are matched
// whole, ignoring case, in the whole file, comments and descriptions included: a client's author reads those too.
func TestNoKubernetesConcepts(t *testing.T) {
	b, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	// The file's own header names the forbidden words, to state the rule: skip its comment lines.
	var lines []string
	for l := range strings.SplitSeq(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			lines = append(lines, l)
		}
	}
	text := strings.Join(lines, "\n")
	forbidden := []string{"kubernetes", "kube", "kubectl", "kubeconfig", "namespace", "namespaces", "pod", "pods",
		"job", "jobs", "statefulset", "statefulsets", "configmap", "configmaps", "secretref", "agentgrant",
		"agentgrants", "pvc", "persistentvolumeclaim", "rbac", "rolebinding", "serviceaccount", "crd", "cluster-admin",
		"label selector", "container"}
	for _, w := range forbidden {
		re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(w) + `\b`)
		if loc := re.FindStringIndex(text); loc != nil {
			line := strings.Count(text[:loc[0]], "\n") + 1
			t.Errorf("%q in the contract (line %d of the file without comments): Angband's vocabulary only", w, line)
		}
	}
}

// Every operation has an id (the generated handlers' and clients' names), a tag, and problems for its errors.
func TestOperations(t *testing.T) {
	doc := load(t)
	ids := map[string]bool{}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			where := method + " " + path
			if op.OperationID == "" {
				t.Errorf("%s: no operationId", where)
			} else if ids[op.OperationID] {
				t.Errorf("%s: operationId %s twice", where, op.OperationID)
			}
			ids[op.OperationID] = true
			if len(op.Tags) != 1 {
				t.Errorf("%s: tags %v, want exactly one", where, op.Tags)
			}
			def := op.Responses.Default()
			if def == nil || def.Ref != "#/components/responses/Problem" {
				t.Errorf("%s: its default response must be the Problem response", where)
			}
		}
	}
}

// Only logging in and the API's own description are open without a token.
func TestSecurity(t *testing.T) {
	doc := load(t)
	open := []string{"getInfo", "startDeviceLogin", "finishDeviceLogin", "startWebLogin", "finishWebLogin", "signUp"}
	if len(doc.Security) != 1 || doc.Security[0]["token"] == nil {
		t.Fatalf("the default security must be the token, got %v", doc.Security)
	}
	for path, item := range doc.Paths.Map() {
		for method, op := range item.Operations() {
			isOpen := op.Security != nil && len(*op.Security) == 0
			if want := slices.Contains(open, op.OperationID); isOpen != want {
				t.Errorf("%s %s (%s): open without a token = %v, want %v", method, path, op.OperationID, isOpen, want)
			}
		}
	}
}

// The problem codes the Problem response lists are exactly those of the Problem schema's enum (but internal, for
// 500s), so a client's author can rely on the description.
func TestProblemCodes(t *testing.T) {
	doc := load(t)
	var enum []string
	for _, v := range doc.Components.Schemas["Problem"].Value.Properties["code"].Value.Enum {
		enum = append(enum, v.(string))
	}
	desc := *doc.Components.Responses["Problem"].Value.Description
	listed := regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(desc, -1)
	var got []string
	for _, m := range listed {
		got = append(got, m[1])
	}
	got = append(got, "internal")
	slices.Sort(enum)
	slices.Sort(got)
	if !slices.Equal(enum, got) {
		t.Errorf("Problem response lists %v, the schema's enum is %v", got, enum)
	}
}
