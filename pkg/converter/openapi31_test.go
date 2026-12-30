package converter

import (
	"encoding/json"
	"testing"

	"github.com/higress-group/openapi-to-mcpserver/pkg/models"
	"github.com/higress-group/openapi-to-mcpserver/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestOpenAPI31Conversion(t *testing.T) {
	doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
paths:
  /items/{itemId}:
    get:
      operationId: getItem
      parameters:
        - name: itemId
          in: path
          required: true
          schema:
            type: string
        - name: q
          in: query
          schema:
            type: ["string", "null"]
        - name: state
          in: query
          schema:
            const: active
        - name: tags
          in: query
          schema:
            type: array
            items:
              const: blue
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                properties:
                  state:
                    const: ok
                  count:
                    const: 42
                  bigCount:
                    const: 9007199254740993
                  hugeCount:
                    const: 18446744073709551617
                  score:
                    type: ["integer", "null"]
                  labels:
                    type: array
                    items:
                      type: ["string", "null"]
                  result:
                    anyOf:
                      - type: string
                      - type: "null"
    post:
      operationId: createItem
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                status:
                  const: active
                count:
                  const: 42
                bigCount:
                  const: 9007199254740993
                hugeCount:
                  const: 18446744073709551617
                ratio:
                  const: 1.5
                flag:
                  const: true
                choice:
                  oneOf:
                    - type: string
                    - type: "null"
                note:
                  type: ["string", "null"]
                  description: keep description
                  format: uuid
                  pattern: "^[a-z]+$"
                  minLength: 2
                  examples: [abc]
                  readOnly: true
                  writeOnly: false
                  deprecated: true
                codes:
                  type: array
                  items:
                    const: c
                nums:
                  type: array
                  items:
                    type: integer
                    minItems: 2
                user:
                  $ref: "#/components/schemas/User"
                  description: overridden user
      responses:
        "200":
          description: ok
components:
  securitySchemes:
    BearerAuth:
      type: http
      scheme: bearer
      x-defaultCredential: token-1
      defaultCredential: legacy-1
    LegacyKey:
      type: apiKey
      in: header
      name: X-API-Key
      defaultCredential: key-1
  schemas:
    User:
      type: object
      description: base user
      properties:
        id:
          type: string
`
	p := parser.NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	require.True(t, p.IsOpenAPI31())

	c := NewConverter(p, models.ConvertOptions{ServerName: "openapi-server"})
	config, err := c.Convert()
	require.NoError(t, err)
	require.Len(t, config.Tools, 2)

	var getTool, postTool *models.Tool
	for index := range config.Tools {
		switch config.Tools[index].Name {
		case "getItem":
			getTool = &config.Tools[index]
		case "createItem":
			postTool = &config.Tools[index]
		}
	}
	require.NotNil(t, getTool)
	require.NotNil(t, postTool)

	getArgs := map[string]models.Arg{}
	for _, arg := range getTool.Args {
		getArgs[arg.Name] = arg
	}
	assert.Equal(t, "string", getArgs["q"].Type)
	assert.Nil(t, getArgs["q"].Enum)
	assert.Equal(t, "string", getArgs["state"].Type)
	assert.Equal(t, []any{"active"}, getArgs["state"].Enum)
	assert.Equal(t, "array", getArgs["tags"].Type)
	assert.Equal(t, "string", getArgs["tags"].Items["type"])
	assert.Equal(t, []any{"blue"}, getArgs["tags"].Items["enum"])

	require.NotNil(t, getTool.OutputSchema)
	outputProps, ok := getTool.OutputSchema["properties"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"type": "string", "enum": []any{"ok"}}, outputProps["state"])
	assert.Equal(t, map[string]any{"type": "integer", "enum": []any{int64(42)}}, outputProps["count"])
	assert.Equal(t, map[string]any{"type": "integer", "enum": []any{int64(9007199254740993)}}, outputProps["bigCount"])
	assert.Equal(t, map[string]any{"type": "integer", "enum": []any{parser.ExactInteger("18446744073709551617")}}, outputProps["hugeCount"])
	assert.Equal(t, map[string]any{"type": "integer"}, outputProps["score"])
	assert.Equal(t, map[string]any{
		"type":  "array",
		"items": map[string]any{"type": "string"},
	}, outputProps["labels"])
	assert.Equal(t, map[string]any{"type": "string"}, outputProps["result"])

	postArgs := map[string]models.Arg{}
	for _, arg := range postTool.Args {
		postArgs[arg.Name] = arg
	}
	assert.Equal(t, "string", postArgs["status"].Type)
	assert.Equal(t, []any{"active"}, postArgs["status"].Enum)
	assert.Equal(t, "integer", postArgs["count"].Type)
	assert.Equal(t, []any{int64(42)}, postArgs["count"].Enum)
	assert.Equal(t, []any{int64(9007199254740993)}, postArgs["bigCount"].Enum)
	assert.Equal(t, []any{parser.ExactInteger("18446744073709551617")}, postArgs["hugeCount"].Enum)
	assert.Equal(t, "number", postArgs["ratio"].Type)
	assert.Equal(t, []any{1.5}, postArgs["ratio"].Enum)
	assert.Equal(t, "boolean", postArgs["flag"].Type)
	assert.Equal(t, []any{true}, postArgs["flag"].Enum)
	assert.Equal(t, "string", postArgs["choice"].Type)
	assert.Nil(t, postArgs["choice"].Enum)
	assert.Equal(t, "string", postArgs["note"].Type)
	assert.Equal(t, "keep description", postArgs["note"].Description)
	assert.Equal(t, "array", postArgs["codes"].Type)
	assert.Equal(t, "string", postArgs["codes"].Items["type"])
	assert.Equal(t, []any{"c"}, postArgs["codes"].Items["enum"])
	assert.Equal(t, "array", postArgs["nums"].Type)
	assert.Equal(t, "integer", postArgs["nums"].Items["type"])
	assert.NotContains(t, postArgs["nums"].Items, "minItems")
	assert.Equal(t, "object", postArgs["user"].Type)
	assert.Equal(t, "overridden user", postArgs["user"].Description)
	userProps, ok := postArgs["user"].Properties["id"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", userProps["type"])

	schemes := map[string]models.SecurityScheme{}
	for _, scheme := range config.Server.SecuritySchemes {
		schemes[scheme.ID] = scheme
	}
	assert.Equal(t, "token-1", schemes["BearerAuth"].DefaultCredential)
	assert.Equal(t, "key-1", schemes["LegacyKey"].DefaultCredential)
}

func TestOpenAPI30OutputBaselineDoesNotUse31Extensions(t *testing.T) {
	doc := `openapi: "3.0.3"
info:
  title: test
  version: "1.0"
paths:
  /items:
    get:
      operationId: getItem
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                properties:
                  state:
                    type: string
                    enum: [ok]
`
	p := parser.NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	require.False(t, p.IsOpenAPI31())

	c := NewConverter(p, models.ConvertOptions{ServerName: "openapi-server"})
	config, err := c.Convert()
	require.NoError(t, err)
	require.Len(t, config.Tools, 1)
	outputProps, ok := config.Tools[0].OutputSchema["properties"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"type": "string"}, outputProps["state"])
}

func TestOpenAPI31AllOfAndRootArrayConversion(t *testing.T) {
	doc := `openapi: "3.1.1"
info:
  title: test
  version: "1.0"
paths:
  /search:
    post:
      operationId: searchItems
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                search:
                  allOf:
                    - $ref: "#/components/schemas/Search"
                  description: search filter
      responses:
        "200":
          description: ok
  /bulk:
    post:
      operationId: bulkItems
      requestBody:
        content:
          application/json:
            schema:
              type: array
              items:
                const: bulk
      responses:
        "200":
          description: ok
components:
  schemas:
    Search:
      type: object
      properties:
        keyword:
          const: match
        page:
          type: ["integer", "null"]
    UnusedConst:
      const: ignored
`
	p := parser.NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	c := NewConverter(p, models.ConvertOptions{ServerName: "openapi-server"})
	config, err := c.Convert()
	require.NoError(t, err)
	require.Len(t, config.Tools, 2)

	tools := map[string]models.Tool{}
	for _, tool := range config.Tools {
		tools[tool.Name] = tool
	}

	searchTool := tools["searchItems"]
	require.Len(t, searchTool.Args, 1)
	searchArg := searchTool.Args[0]
	assert.Equal(t, "object", searchArg.Type)
	assert.Equal(t, "search filter", searchArg.Description)
	keyword, ok := searchArg.Properties["keyword"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", keyword["type"])
	assert.Equal(t, []any{"match"}, keyword["enum"])
	page, ok := searchArg.Properties["page"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "integer", page["type"])

	bulkTool := tools["bulkItems"]
	require.Len(t, bulkTool.Args, 1)
	bulkArg := bulkTool.Args[0]
	assert.Equal(t, "array", bulkArg.Type)
	assert.Equal(t, "string", bulkArg.Items["type"])
	assert.Equal(t, []any{"bulk"}, bulkArg.Items["enum"])
}

func TestOpenAPI31RecursiveRefConversion(t *testing.T) {
	doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
components:
  schemas:
    Node:
      type: object
      properties:
        value:
          type: string
        next:
          $ref: "#/components/schemas/Node"
          description: next node
paths:
  /nodes:
    post:
      operationId: createNode
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Node"
      responses:
        "200":
          description: ok
`
	p := parser.NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	c := NewConverter(p, models.ConvertOptions{ServerName: "openapi-server"})
	config, err := c.Convert()
	require.NoError(t, err)
	require.Len(t, config.Tools, 1)

	args := map[string]models.Arg{}
	for _, arg := range config.Tools[0].Args {
		args[arg.Name] = arg
	}
	assert.Equal(t, "object", args["next"].Type)
	assert.Equal(t, "next node", args["next"].Description)
	value, ok := args["next"].Properties["value"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", value["type"])
}

func TestOpenAPI31OversizedIntegerConstSerialization(t *testing.T) {
	doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
paths:
  /items:
    post:
      operationId: createItem
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                hugeCount:
                  const: 18446744073709551617
      responses:
        "200":
          description: ok
`
	p := parser.NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	c := NewConverter(p, models.ConvertOptions{ServerName: "openapi-server"})
	config, err := c.Convert()
	require.NoError(t, err)

	yamlBytes, err := yaml.Marshal(config)
	require.NoError(t, err)
	assert.Contains(t, string(yamlBytes), "18446744073709551617")
	assert.NotContains(t, string(yamlBytes), `"18446744073709551617"`)

	jsonBytes, err := json.Marshal(config)
	require.NoError(t, err)
	assert.Contains(t, string(jsonBytes), "18446744073709551617")
	assert.NotContains(t, string(jsonBytes), `"18446744073709551617"`)
}
