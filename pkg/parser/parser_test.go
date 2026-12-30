package parser

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func minimalDocument(versionLine string) string {
	return fmt.Sprintf(`%s
info:
  title: test
  version: "1.0"
paths: {}
`, versionLine)
}

func schemaDocument(version, schemaYAML string) string {
	return fmt.Sprintf(`%s
info:
  title: test
  version: "1.0"
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
%s
      responses:
        "200":
          description: ok
`, version, indentYAML(schemaYAML, 14))
}

func indentYAML(value string, spaces int) string {
	prefix := strings.Repeat(" ", spaces)
	lines := strings.Split(value, "\n")
	for index, line := range lines {
		if line == "" {
			continue
		}
		lines[index] = prefix + line
	}
	return strings.Join(lines, "\n")
}

func TestParseDocumentVersionValidation(t *testing.T) {
	allowed := []struct {
		name        string
		versionLine string
		is31        bool
	}{
		{name: "swagger 2.0", versionLine: `swagger: "2.0"`},
		{name: "openapi 3.0.0", versionLine: `openapi: "3.0.0"`},
		{name: "openapi 3.0.3", versionLine: `openapi: "3.0.3"`},
		{name: "openapi 3.1.0", versionLine: `openapi: "3.1.0"`, is31: true},
		{name: "openapi 3.1.1", versionLine: `openapi: "3.1.1"`, is31: true},
	}

	for _, tc := range allowed {
		t.Run(tc.name, func(t *testing.T) {
			p := NewParser()
			require.NoError(t, p.Parse([]byte(minimalDocument(tc.versionLine))))
			assert.Equal(t, tc.is31, p.IsOpenAPI31())
		})
	}

	invalid := []struct {
		name     string
		document string
		contains string
	}{
		{
			name:     "missing version",
			document: "info:\n  title: test\n  version: 1\npaths: {}\n",
			contains: "missing",
		},
		{
			name:     "missing version but empty paths",
			document: "paths: {}\n",
			contains: "missing",
		},
		{
			name:     "mcp server config without version",
			document: "server:\n  name: demo\ntools: []\n",
			contains: "missing",
		},
		{
			name:     "openapi without patch",
			document: minimalDocument(`openapi: "3.0"`),
			contains: "3.0",
		},
		{
			name:     "openapi 3.1 without patch",
			document: minimalDocument(`openapi: "3.1"`),
			contains: "3.1",
		},
		{
			name:     "openapi prerelease suffix",
			document: minimalDocument(`openapi: "3.1.0-rc1"`),
			contains: "3.1.0-rc1",
		},
		{
			name:     "openapi unsupported minor",
			document: minimalDocument(`openapi: "3.2.0"`),
			contains: "3.2.0",
		},
		{
			name:     "swagger unsupported version",
			document: minimalDocument(`swagger: "1.2"`),
			contains: "1.2",
		},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			p := NewParser()
			err := p.Parse([]byte(tc.document))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.contains)
		})
	}
}

func TestOpenAPI31SchemaNormalization(t *testing.T) {
	doc := schemaDocument(`openapi: "3.1.0"`, `type: object
properties:
  nullableString:
    type: ["string", "null"]
  nullableInt:
    type: ["integer", "null"]
  anyOfString:
    anyOf:
      - type: string
      - type: "null"
  oneOfString:
    oneOf:
      - type: string
      - type: "null"
  status:
    const: active
  count:
    const: 42
  flag:
    const: true
  ignored:
    type: string
    format: uuid
    minLength: 1
    maxLength: 20
    pattern: "^[a-z]+$"
    examples: [abc]
    readOnly: true
    writeOnly: false
    deprecated: true
`)
	p := NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	require.True(t, p.IsOpenAPI31())

	pathItem := p.GetPaths()["/items"]
	require.NotNil(t, pathItem)
	require.NotNil(t, pathItem.Post)

	rootSchema := pathItem.Post.RequestBody.Value.Content["application/json"].Schema.Value
	assert.Equal(t, "object", rootSchema.Type)
	assert.Equal(t, "string", rootSchema.Properties["nullableString"].Value.Type)
	assert.Equal(t, "integer", rootSchema.Properties["nullableInt"].Value.Type)
	assert.Equal(t, "string", rootSchema.Properties["anyOfString"].Value.Type)
	assert.Equal(t, "string", rootSchema.Properties["oneOfString"].Value.Type)
	assert.Equal(t, "string", rootSchema.Properties["status"].Value.Type)
	assert.Equal(t, []any{"active"}, rootSchema.Properties["status"].Value.Enum)
	assert.Equal(t, "integer", rootSchema.Properties["count"].Value.Type)
	assert.Equal(t, []any{int64(42)}, rootSchema.Properties["count"].Value.Enum)
	assert.Equal(t, "boolean", rootSchema.Properties["flag"].Value.Type)
	assert.Equal(t, []any{true}, rootSchema.Properties["flag"].Value.Enum)

	ignored := rootSchema.Properties["ignored"].Value
	assert.Empty(t, ignored.Format)
	assert.Empty(t, ignored.Pattern)
	assert.Equal(t, uint64(0), ignored.MinLength)
	assert.Nil(t, ignored.MaxLength)
}

func TestOpenAPI31SchemaErrors(t *testing.T) {
	cases := []struct {
		name   string
		schema string
	}{
		{
			name:   "multiple non-null type",
			schema: "type: object\nproperties:\n  value:\n    type: [string, integer]",
		},
		{
			name:   "multiple non-null type with null",
			schema: "type: object\nproperties:\n  value:\n    type: [string, integer, \"null\"]",
		},
		{
			name:   "null only type",
			schema: "type: object\nproperties:\n  value:\n    type: [\"null\"]",
		},
		{
			name:   "multiple non-null anyOf",
			schema: "type: object\nproperties:\n  value:\n    anyOf:\n      - type: string\n      - type: integer",
		},
		{
			name:   "multiple non-null oneOf",
			schema: "type: object\nproperties:\n  value:\n    oneOf:\n      - type: string\n      - type: integer",
		},
		{
			name:   "object const",
			schema: "type: object\nproperties:\n  value:\n    const: {}",
		},
		{
			name:   "array const",
			schema: "type: object\nproperties:\n  value:\n    const: []",
		},
		{
			name:   "null const",
			schema: "type: object\nproperties:\n  value:\n    const: null",
		},
		{
			name:   "const with enum",
			schema: "type: object\nproperties:\n  value:\n    const: active\n    enum: [active, disabled]",
		},
		{
			name:   "not keyword",
			schema: "type: object\nproperties:\n  value:\n    not:\n      type: string",
		},
		{
			name:   "if then else keywords",
			schema: "type: object\nproperties:\n  value:\n    if:\n      type: string\n    then:\n      minLength: 1\n    else:\n      type: integer",
		},
		{
			name:   "prefixItems keyword",
			schema: "type: array\nprefixItems:\n  - type: string",
		},
		{
			name:   "patternProperties keyword",
			schema: "type: object\npatternProperties:\n  \"^x-\":\n    type: string",
		},
		{
			name:   "dependentSchemas keyword",
			schema: "type: object\ndependentSchemas:\n  name:\n    properties:\n      age:\n        type: integer",
		},
		{
			name:   "boolean true property schema",
			schema: "type: object\nproperties:\n  value: true",
		},
		{
			name:   "boolean false property schema",
			schema: "type: object\nproperties:\n  value: false",
		},
		{
			name:   "ref sibling unsupported assertion",
			schema: "type: object\nproperties:\n  value:\n    $ref: \"#/components/schemas/Name\"\n    not:\n      type: string",
		},
		{
			name:   "ref sibling structural assertion",
			schema: "type: object\nproperties:\n  value:\n    $ref: \"#/components/schemas/Name\"\n    type: string",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := fmt.Sprintf(`openapi: "3.1.0"
info:
  title: test
  version: "1.0"
components:
  schemas:
    Name:
      type: string
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
%s
      responses:
        "200":
          description: ok
`, indentYAML(tc.schema, 14))
			p := NewParser()
			err := p.Parse([]byte(doc))
			require.Error(t, err)
		})
	}
}

func TestOpenAPI31IgnoredConstraintsWebhooksAndUnusedComponents(t *testing.T) {
	doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
webhooks:
  event:
    post:
      requestBody:
        content:
          application/json:
            schema:
              not:
                type: string
components:
  schemas:
    UnusedUnsupported:
      type: object
      properties:
        denied:
          not:
            type: string
        booleanSchema: true
    Good:
      type: string
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                name:
                  type: string
                  examples: [a]
                  minimum: 1
                  exclusiveMinimum: 0
                  minLength: 1
                  pattern: "^[a-z]+$"
                  format: email
                  readOnly: true
                  deprecated: true
                nums:
                  type: array
                  items:
                    type: ["integer", "null"]
                  minItems: 2
                good:
                  $ref: "#/components/schemas/Good"
      responses:
        "200":
          description: ok
`
	p := NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	require.True(t, p.IsOpenAPI31())
	assert.Contains(t, p.GetPaths(), "/items")
}

func TestOpenAPI31RefSiblingAnnotationMerge(t *testing.T) {
	doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
components:
  schemas:
    User:
      type: object
      description: base user
      properties:
        id:
          type: string
paths:
  /users:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                user:
                  $ref: "#/components/schemas/User"
                  description: overridden user
      responses:
        "200":
          description: ok
`
	p := NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	schema := p.GetPaths()["/users"].Post.RequestBody.Value.Content["application/json"].Schema.Value
	user := schema.Properties["user"].Value
	assert.Equal(t, "object", user.Type)
	assert.Equal(t, "overridden user", user.Description)
	require.Contains(t, user.Properties, "id")
	assert.Equal(t, "string", user.Properties["id"].Value.Type)
}

func TestOpenAPI30RefSiblingAndKeywordsKeepLegacyBehavior(t *testing.T) {
	doc := `openapi: "3.0.0"
info:
  title: test
  version: "1.0"
components:
  schemas:
    User:
      type: object
      properties:
        id:
          type: string
paths:
  /users:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                user:
                  $ref: "#/components/schemas/User"
                  description: ignored in 3.0
                  not:
                    type: string
                choice:
                  oneOf:
                    - type: string
                    - type: integer
      responses:
        "200":
          description: ok
`
	p := NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	assert.False(t, p.IsOpenAPI31())
	schema := p.GetPaths()["/users"].Post.RequestBody.Value.Content["application/json"].Schema.Value
	user := schema.Properties["user"].Value
	assert.Equal(t, "object", user.Type)
	assert.Empty(t, user.Description)
}

func TestOpenAPI31ExactIntegerConstPreserved(t *testing.T) {
	yamlDoc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                big:
                  const: 9007199254740993
                negativeBig:
                  const: -9007199254740993
      responses:
        "200":
          description: ok
`
	jsonDoc := `{"openapi":"3.1.0","info":{"title":"test","version":"1.0"},"paths":{"/items":{"post":{"requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"big":{"const":9007199254740993},"negativeBig":{"const":-9007199254740993}}}}}},"responses":{"200":{"description":"ok"}}}}}}`

	for name, doc := range map[string]string{"YAML": yamlDoc, "JSON": jsonDoc} {
		t.Run(name, func(t *testing.T) {
			p := NewParser()
			require.NoError(t, p.Parse([]byte(doc)))
			schema := p.GetPaths()["/items"].Post.RequestBody.Value.Content["application/json"].Schema.Value
			assert.Equal(t, "integer", schema.Properties["big"].Value.Type)
			assert.Equal(t, []any{int64(9007199254740993)}, schema.Properties["big"].Value.Enum)
			assert.Equal(t, []any{int64(-9007199254740993)}, schema.Properties["negativeBig"].Value.Enum)
			assert.NotContains(t, schema.Properties["big"].Value.Extensions, exactIntegerConstExtension)
		})
	}
}

func TestOpenAPI31ExactIntegerConstBeyondUint64Preserved(t *testing.T) {
	yamlDoc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
paths:
  /items:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                huge:
                  const: 18446744073709551617
                hugeNegative:
                  const: -18446744073709551617
      responses:
        "200":
          description: ok
`
	jsonDoc := `{"openapi":"3.1.0","info":{"title":"test","version":"1.0"},"paths":{"/items":{"post":{"requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"huge":{"const":18446744073709551617},"hugeNegative":{"const":-18446744073709551617}}}}}},"responses":{"200":{"description":"ok"}}}}}}`

	for name, doc := range map[string]string{"YAML": yamlDoc, "JSON": jsonDoc} {
		t.Run(name, func(t *testing.T) {
			p := NewParser()
			require.NoError(t, p.Parse([]byte(doc)))
			schema := p.GetPaths()["/items"].Post.RequestBody.Value.Content["application/json"].Schema.Value
			huge := schema.Properties["huge"].Value
			assert.Equal(t, "integer", huge.Type)
			assert.Equal(t, []any{ExactInteger("18446744073709551617")}, huge.Enum)
			assert.NotContains(t, huge.Extensions, exactIntegerConstExtension)
			negative := schema.Properties["hugeNegative"].Value
			assert.Equal(t, "integer", negative.Type)
			assert.Equal(t, []any{ExactInteger("-18446744073709551617")}, negative.Enum)
			assert.NotContains(t, negative.Extensions, exactIntegerConstExtension)
		})
	}
}

func TestOpenAPI31RecursiveRefAliasCycle(t *testing.T) {
	doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
components:
  schemas:
    Alias:
      $ref: "#/components/schemas/Node"
      description: alias node
    Node:
      type: object
      properties:
        child:
          $ref: "#/components/schemas/Alias"
paths:
  /nodes:
    post:
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Node"
      responses:
        "200":
          description: ok
`
	p := NewParser()
	require.NoError(t, p.Parse([]byte(doc)))
	schema := p.GetPaths()["/nodes"].Post.RequestBody.Value.Content["application/json"].Schema.Value
	assert.Equal(t, "object", schema.Type)
	child := schema.Properties["child"].Value
	require.NotNil(t, child)
	assert.Equal(t, "object", child.Type)
	assert.Equal(t, "alias node", child.Description)
	require.NotNil(t, child.Properties["child"].Value)
	assert.Equal(t, "object", child.Properties["child"].Value.Type)
}

func TestOpenAPI31RecursiveRefSiblingAnnotations(t *testing.T) {
	t.Run("self reference", func(t *testing.T) {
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
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/Node"
      responses:
        "200":
          description: ok
`
		p := NewParser()
		require.NoError(t, p.Parse([]byte(doc)))
		schema := p.GetPaths()["/nodes"].Post.RequestBody.Value.Content["application/json"].Schema.Value
		next := schema.Properties["next"].Value
		assert.Equal(t, "object", next.Type)
		assert.Equal(t, "next node", next.Description)
		assert.Equal(t, "string", next.Properties["value"].Value.Type)
		require.NotNil(t, next.Properties["next"].Value)
		assert.Equal(t, "object", next.Properties["next"].Value.Type)
	})

	t.Run("mutual reference", func(t *testing.T) {
		doc := `openapi: "3.1.0"
info:
  title: test
  version: "1.0"
components:
  schemas:
    A:
      type: object
      properties:
        b:
          $ref: "#/components/schemas/B"
          description: b field
    B:
      type: object
      properties:
        a:
          $ref: "#/components/schemas/A"
          description: a field
paths:
  /nodes:
    post:
      requestBody:
        content:
          application/json:
            schema:
              $ref: "#/components/schemas/A"
      responses:
        "200":
          description: ok
`
		p := NewParser()
		require.NoError(t, p.Parse([]byte(doc)))
		schema := p.GetPaths()["/nodes"].Post.RequestBody.Value.Content["application/json"].Schema.Value
		b := schema.Properties["b"].Value
		assert.Equal(t, "object", b.Type)
		assert.Equal(t, "b field", b.Description)
		a := b.Properties["a"].Value
		require.NotNil(t, a)
		assert.Equal(t, "object", a.Type)
		assert.Equal(t, "a field", a.Description)
		require.NotNil(t, a.Properties["b"].Value)
		assert.Equal(t, "object", a.Properties["b"].Value.Type)
	})
}
