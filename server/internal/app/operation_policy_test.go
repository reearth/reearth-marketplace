package app

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-marketplace/server/internal/adapter/gql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const operationPolicyFile = "testdata/operation_policy.snapshot.json"

var operationClasses = []string{
	"public",
	"public-filtered",
	"caller-only",
	"signed-in",
	"owner",
	"not-implemented",
	"m2m",
}

func listOperations(t *testing.T) []string {
	t.Helper()
	var ops []string
	schema := gql.NewExecutableSchema(gql.Config{}).Schema()
	for _, def := range []string{schema.Query.Name, schema.Mutation.Name} {
		for _, f := range schema.Types[def].Fields {
			if !strings.HasPrefix(f.Name, "__") {
				ops = append(ops, def+"."+f.Name)
			}
		}
	}
	e := initEcho(&ServerConfig{Config: &Config{}, Debug: true})
	for _, r := range e.Routes() {
		if r.Method != echo.RouteNotFound {
			ops = append(ops, r.Method+" "+r.Path)
		}
	}
	slices.Sort(ops)
	return slices.Compact(ops)
}

func TestOperationPolicy(t *testing.T) {
	b, err := os.ReadFile(operationPolicyFile)
	require.NoError(t, err)
	var policy map[string]string
	require.NoError(t, json.Unmarshal(b, &policy))

	ops := listOperations(t)
	for _, op := range ops {
		class, ok := policy[op]
		if !assert.True(t, ok, "%s is not classified in %s", op, operationPolicyFile) {
			continue
		}
		assert.Contains(t, operationClasses, class, "%s has an unknown class", op)
	}
	for op := range policy {
		assert.Contains(t, ops, op, "%s is classified in %s but no longer exists", op, operationPolicyFile)
	}
}
