package parser

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"gopkg.in/yaml.v3"
)

type documentVersion struct {
	IsOpenAPI31 bool
}

// ExactInteger 保存超出 Go 原生 64 位整型范围的整数常量值。
// 它同时实现 JSON/YAML 数字序列化，避免在生成 MCP 配置时被加引号或丢精度。
type ExactInteger string

// MarshalJSON 按原始十进制整数字面量输出 JSON 数字。
func (value ExactInteger) MarshalJSON() ([]byte, error) {
	if _, ok := new(big.Int).SetString(string(value), 10); !ok {
		return nil, fmt.Errorf("invalid exact integer %q", value)
	}
	return []byte(value), nil
}

// MarshalYAML 输出未加引号的 YAML 整数节点。
func (value ExactInteger) MarshalYAML() (any, error) {
	if _, ok := new(big.Int).SetString(string(value), 10); !ok {
		return nil, fmt.Errorf("invalid exact integer %q", value)
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: string(value)}, nil
}

// decodeRawDocument decodes JSON/YAML into the generic tree used for version
// admission, keeping legacy decoding behavior for non-3.1 documents.
func decodeRawDocument(data []byte) (map[string]any, error) {
	var decoded any
	if err := yaml.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("failed to decode document: %w", err)
	}
	root, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("document root must be an object")
	}
	return root, nil
}

// decodeOpenAPI31RawDocument decodes an OpenAPI 3.1 document while preserving
// oversized integer literals before yaml converts them to float64.
func decodeOpenAPI31RawDocument(data []byte) (map[string]any, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf("failed to decode document: %w", err)
	}
	if len(document.Content) == 0 {
		return nil, fmt.Errorf("document root must be an object")
	}
	decoded, err := decodeRawNode(document.Content[0])
	if err != nil {
		return nil, fmt.Errorf("failed to decode document: %w", err)
	}
	root, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("document root must be an object")
	}
	return root, nil
}

// decodeRawNode 递归解码 YAML/JSON 节点，并在 yaml 默认转成 float64 前保留超大整数。
func decodeRawNode(node *yaml.Node) (any, error) {
	if node == nil {
		return nil, nil
	}
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 0 {
			return nil, nil
		}
		return decodeRawNode(node.Content[0])
	case yaml.AliasNode:
		if node.Alias != nil {
			return decodeRawNode(node.Alias)
		}
	case yaml.MappingNode:
		return decodeRawMapping(node)
	case yaml.SequenceNode:
		result := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			value, err := decodeRawNode(child)
			if err != nil {
				return nil, err
			}
			result = append(result, value)
		}
		return result, nil
	case yaml.ScalarNode:
		if node.ShortTag() == "!!int" || node.ShortTag() == "!!float" {
			if value, ok := decodeExactIntegerNode(node); ok {
				return value, nil
			}
		}
	}
	var decoded any
	if err := node.Decode(&decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

// decodeRawMapping 递归解码映射，并保留 YAML merge key 的显式字段优先语义。
func decodeRawMapping(node *yaml.Node) (map[string]any, error) {
	result := make(map[string]any, len(node.Content)/2)
	merges := make([]map[string]any, 0)
	for index := 0; index+1 < len(node.Content); index += 2 {
		keyNode := node.Content[index]
		valueNode := node.Content[index+1]
		if keyNode.ShortTag() == "!!merge" {
			mergedValue, err := decodeRawNode(valueNode)
			if err != nil {
				return nil, err
			}
			switch typed := mergedValue.(type) {
			case map[string]any:
				merges = append(merges, typed)
			case []any:
				for _, item := range typed {
					itemMap, ok := item.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("mapping merge value must be a mapping")
					}
					merges = append(merges, itemMap)
				}
			default:
				return nil, fmt.Errorf("mapping merge value must be a mapping")
			}
			continue
		}
		if keyNode.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("mapping key must be a scalar")
		}
		value, err := decodeRawNode(valueNode)
		if err != nil {
			return nil, err
		}
		result[keyNode.Value] = value
	}
	for _, merged := range merges {
		for key, value := range merged {
			if _, exists := result[key]; !exists {
				result[key] = value
			}
		}
	}
	return result, nil
}

// decodeExactIntegerNode 解析超出 int64/uint64 范围的 YAML/JSON 整数字面量。
func decodeExactIntegerNode(node *yaml.Node) (ExactInteger, bool) {
	cleaned := strings.ReplaceAll(node.Value, "_", "")
	value, ok := new(big.Int).SetString(cleaned, 0)
	if !ok {
		return "", false
	}
	if value.IsInt64() || (value.Sign() >= 0 && value.IsUint64()) {
		return "", false
	}
	return ExactInteger(value.String()), true
}

// detectDocumentVersion validates the document-level version fields before
// any paths/schema processing so empty documents cannot bypass admission.
func detectDocumentVersion(root map[string]any) (documentVersion, error) {
	if value, exists := root["openapi"]; exists {
		version, ok := value.(string)
		if !ok {
			return documentVersion{}, fmt.Errorf("unsupported OpenAPI version %v: only 3.0.x and 3.1.x are supported", value)
		}
		if !isAllowedOpenAPIVersion(version) {
			return documentVersion{}, fmt.Errorf("unsupported OpenAPI version %q: only 3.0.x and 3.1.x with numeric patch are supported", version)
		}
		return documentVersion{IsOpenAPI31: strings.HasPrefix(version, "3.1.")}, nil
	}

	if value, exists := root["swagger"]; exists {
		version, ok := value.(string)
		if !ok || version != "2.0" {
			return documentVersion{}, fmt.Errorf("unsupported Swagger version %v: only \"2.0\" is supported", value)
		}
		return documentVersion{}, nil
	}

	return documentVersion{}, fmt.Errorf("missing document version: declare swagger \"2.0\" or openapi \"3.0.x\"/\"3.1.x\"")
}

func isAllowedOpenAPIVersion(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 || parts[0] != "3" || (parts[1] != "0" && parts[1] != "1") || parts[2] == "" {
		return false
	}
	for _, r := range parts[2] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

const exactIntegerConstExtension = "x-mcp-openapi31-exact-integer-const"

var unsupported31Keywords = map[string]bool{
	"not":                   true,
	"if":                    true,
	"then":                  true,
	"else":                  true,
	"prefixItems":           true,
	"patternProperties":     true,
	"dependentSchemas":      true,
	"dependentRequired":     true,
	"propertyNames":         true,
	"contains":              true,
	"minContains":           true,
	"maxContains":           true,
	"unevaluatedProperties": true,
	"unevaluatedItems":      true,
	"contentSchema":         true,
	"$dynamicRef":           true,
	"additionalItems":       true,
}

var ignored31Keywords = map[string]bool{
	"examples":         true,
	"example":          true,
	"minimum":          true,
	"maximum":          true,
	"exclusiveMinimum": true,
	"exclusiveMaximum": true,
	"multipleOf":       true,
	"minLength":        true,
	"maxLength":        true,
	"pattern":          true,
	"format":           true,
	"minItems":         true,
	"maxItems":         true,
	"uniqueItems":      true,
	"minProperties":    true,
	"maxProperties":    true,
	"readOnly":         true,
	"writeOnly":        true,
	"deprecated":       true,
	"contentEncoding":  true,
	"contentMediaType": true,
}

type openapi31Normalizer struct {
	root map[string]any
}

func normalizeOpenAPI31Document(root map[string]any) error {
	n := &openapi31Normalizer{root: root}
	if err := n.normalizePaths(); err != nil {
		return err
	}
	n.sanitizeDocumentForLoader()
	return nil
}

func (n *openapi31Normalizer) normalizePaths() error {
	pathsValue, exists := n.root["paths"]
	if !exists || pathsValue == nil {
		return nil
	}
	paths, ok := pathsValue.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid paths: expected object")
	}

	for path, itemValue := range paths {
		item, ok := itemValue.(map[string]any)
		if !ok {
			continue
		}
		if err := n.normalizeParameterList(item["parameters"], fmt.Sprintf("paths.%s.parameters", path), map[string]bool{}); err != nil {
			return err
		}
		for _, method := range []string{"get", "post", "put", "delete", "options", "head", "patch", "trace"} {
			opValue, exists := item[method]
			if !exists {
				continue
			}
			op, ok := opValue.(map[string]any)
			if !ok {
				continue
			}
			prefix := fmt.Sprintf("paths.%s.%s", path, method)
			if err := n.normalizeParameterList(op["parameters"], prefix+".parameters", map[string]bool{}); err != nil {
				return err
			}
			if err := n.normalizeRequestBody(op["requestBody"], prefix+".requestBody", map[string]bool{}); err != nil {
				return err
			}
			if err := n.normalizeResponses(op["responses"], prefix+".responses", map[string]bool{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (n *openapi31Normalizer) normalizeParameterList(value any, path string, stack map[string]bool) error {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	for index, entry := range list {
		entryPath := fmt.Sprintf("%s[%d]", path, index)
		param, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		resolved, err := n.resolveObjectRef(param)
		if err != nil {
			return fmt.Errorf("%s: %w", entryPath, err)
		}
		if resolved == nil {
			continue
		}
		if schemaValue, exists := resolved["schema"]; exists {
			normalized, err := n.normalizeSchema(schemaValue, entryPath+".schema", stack, false)
			if err != nil {
				return err
			}
			resolved["schema"] = normalized
		}
		if err := n.normalizeContentSchemas(resolved["content"], entryPath+".content", stack); err != nil {
			return err
		}
	}
	return nil
}

func (n *openapi31Normalizer) normalizeRequestBody(value any, path string, stack map[string]bool) error {
	if value == nil {
		return nil
	}
	body, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	resolved, err := n.resolveObjectRef(body)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if resolved == nil {
		return nil
	}
	return n.normalizeContentSchemas(resolved["content"], path+".content", stack)
}

func (n *openapi31Normalizer) normalizeResponses(value any, path string, stack map[string]bool) error {
	if value == nil {
		return nil
	}
	responses, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	for code, responseValue := range responses {
		response, ok := responseValue.(map[string]any)
		if !ok {
			continue
		}
		resolved, err := n.resolveObjectRef(response)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", path, code, err)
		}
		if resolved == nil {
			continue
		}
		if err := n.normalizeContentSchemas(resolved["content"], fmt.Sprintf("%s.%s.content", path, code), stack); err != nil {
			return err
		}
	}
	return nil
}

func (n *openapi31Normalizer) normalizeContentSchemas(value any, path string, stack map[string]bool) error {
	if value == nil {
		return nil
	}
	content, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	for contentType, mediaValue := range content {
		media, ok := mediaValue.(map[string]any)
		if !ok {
			continue
		}
		if schemaValue, exists := media["schema"]; exists {
			normalized, err := n.normalizeSchema(schemaValue, fmt.Sprintf("%s.%s.schema", path, contentType), stack, false)
			if err != nil {
				return err
			}
			media["schema"] = normalized
		}
	}
	return nil
}

func (n *openapi31Normalizer) resolveObjectRef(object map[string]any) (map[string]any, error) {
	seen := map[string]bool{}
	for {
		ref, ok := object["$ref"].(string)
		if !ok {
			return object, nil
		}
		if seen[ref] {
			return nil, fmt.Errorf("cyclic reference %q", ref)
		}
		seen[ref] = true
		target, err := n.lookupLocalRef(ref)
		if err != nil {
			return nil, err
		}
		next, ok := target.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("reference %q does not point to an object", ref)
		}
		object = next
	}
}

func (n *openapi31Normalizer) lookupLocalRef(ref string) (any, error) {
	if !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("unsupported external reference %q", ref)
	}
	var current any = n.root
	for _, rawPart := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		part := strings.ReplaceAll(strings.ReplaceAll(rawPart, "~1", "/"), "~0", "~")
		object, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("reference %q cannot be resolved", ref)
		}
		next, exists := object[part]
		if !exists {
			return nil, fmt.Errorf("reference %q cannot be resolved", ref)
		}
		current = next
	}
	return current, nil
}

func (n *openapi31Normalizer) normalizeSchema(node any, path string, stack map[string]bool, preserveCyclicRefs bool) (any, error) {
	for {
		if _, isBool := node.(bool); isBool {
			return nil, fmt.Errorf("%s: boolean schema is not supported", path)
		}
		schema, ok := node.(map[string]any)
		if !ok || schema == nil {
			return nil, fmt.Errorf("%s: schema must be an object", path)
		}

		for keyword := range schema {
			if unsupported31Keywords[keyword] {
				return nil, fmt.Errorf("%s: OpenAPI 3.1 keyword %q is not supported", path, keyword)
			}
		}

		if refValue, hasRef := schema["$ref"]; hasRef {
			ref, ok := refValue.(string)
			if !ok || ref == "" {
				return nil, fmt.Errorf("%s: $ref must be a non-empty string", path)
			}
			return n.normalizeRefSchema(schema, ref, path, stack, preserveCyclicRefs)
		}

		if _, hasAnyOf := schema["anyOf"]; hasAnyOf {
			if _, hasOneOf := schema["oneOf"]; hasOneOf {
				return nil, fmt.Errorf("%s: combining anyOf and oneOf is not supported", path)
			}
			if err := n.normalizeNullableCombination(schema, "anyOf", path, stack, preserveCyclicRefs); err != nil {
				return nil, err
			}
			continue
		}
		if _, hasOneOf := schema["oneOf"]; hasOneOf {
			if err := n.normalizeNullableCombination(schema, "oneOf", path, stack, preserveCyclicRefs); err != nil {
				return nil, err
			}
			continue
		}

		if err := normalizeTypeKeyword(schema, path); err != nil {
			return nil, err
		}
		if err := normalizeConstKeyword(schema, path); err != nil {
			return nil, err
		}
		for keyword := range ignored31Keywords {
			delete(schema, keyword)
		}

		if err := n.normalizeNestedSchemas(schema, path, stack, preserveCyclicRefs); err != nil {
			return nil, err
		}
		return schema, nil
	}
}

func (n *openapi31Normalizer) normalizeRefSchema(schema map[string]any, ref string, path string, stack map[string]bool, preserveCyclicRefs bool) (any, error) {
	siblings := make(map[string]any)
	for key, value := range schema {
		if key == "$ref" {
			continue
		}
		merge, err := classifyRefSibling(key)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if merge {
			siblings[key] = value
		}
	}

	if len(siblings) == 0 {
		if !stack[ref] {
			target, err := n.lookupLocalRef(ref)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			normalized, err := n.normalizeSchema(target, path, withStack(stack, ref), preserveCyclicRefs)
			if err != nil {
				return nil, err
			}
			if targetMap, ok := target.(map[string]any); ok {
				if normalizedMap, ok := normalized.(map[string]any); ok {
					replaceSchemaMap(targetMap, normalizedMap)
				}
			}
		}
		return schema, nil
	}

	if preserveCyclicRefs && n.refChainTouchesStack(ref, stack) {
		// Keep the back-edge $ref instead of expanding infinitely; sibling annotations are applied one level up.
		for key := range schema {
			if key != "$ref" {
				delete(schema, key)
			}
		}
		return schema, nil
	}

	target, cyclic, err := n.resolveRefTargetForSibling(ref, path, stack, preserveCyclicRefs)
	if err != nil {
		return nil, err
	}
	if cyclic {
		// Deep-copy the target before merging siblings so the recursive edge does not create a Go map cycle.
		merged := deepCloneSchemaMap(target)
		for key, value := range siblings {
			merged[key] = deepCloneValue(value)
		}
		return n.normalizeSchema(merged, path, stack, true)
	}
	merged := cloneSchemaMap(target)
	for key, value := range siblings {
		merged[key] = value
	}
	for key := range schema {
		delete(schema, key)
	}
	for key, value := range merged {
		schema[key] = value
	}
	return schema, nil
}

func (n *openapi31Normalizer) resolveRefTargetForSibling(ref string, path string, stack map[string]bool, preserveCyclicRefs bool) (map[string]any, bool, error) {
	seen := map[string]bool{}
	currentRef := ref
	for {
		if seen[currentRef] {
			return nil, false, fmt.Errorf("%s: cyclic $ref %q cannot be resolved to a schema", path, currentRef)
		}
		seen[currentRef] = true
		value, err := n.lookupLocalRef(currentRef)
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		target, ok := value.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("%s: reference %q does not point to a schema object", path, currentRef)
		}
		onStack := stack[currentRef]
		if !onStack {
			normalized, err := n.normalizeSchema(target, path, withStack(stack, currentRef), preserveCyclicRefs)
			if err != nil {
				return nil, false, err
			}
			if normalizedMap, ok := normalized.(map[string]any); ok {
				replaceSchemaMap(target, normalizedMap)
			}
		}
		nextRef, isRef := target["$ref"].(string)
		if !isRef {
			return target, onStack, nil
		}
		currentRef = nextRef
	}
}

func (n *openapi31Normalizer) refChainTouchesStack(ref string, stack map[string]bool) bool {
	seen := map[string]bool{}
	currentRef := ref
	for {
		if stack[currentRef] {
			return true
		}
		if seen[currentRef] {
			return false
		}
		seen[currentRef] = true
		value, err := n.lookupLocalRef(currentRef)
		if err != nil {
			return false
		}
		target, ok := value.(map[string]any)
		if !ok {
			return false
		}
		nextRef, isRef := target["$ref"].(string)
		if !isRef {
			return false
		}
		currentRef = nextRef
	}
}

func classifyRefSibling(key string) (merge bool, err error) {
	if unsupported31Keywords[key] {
		return false, fmt.Errorf("OpenAPI 3.1 $ref sibling keyword %q is not supported", key)
	}
	if ignored31Keywords[key] {
		return false, nil
	}
	switch key {
	case "title", "description", "summary", "default", "xml", "externalDocs", "nullable":
		return true, nil
	case "$comment", "$id", "$schema", "$anchor":
		return false, nil
	}
	if strings.HasPrefix(key, "x-") {
		return true, nil
	}
	return false, fmt.Errorf("OpenAPI 3.1 $ref sibling assertion %q is not supported", key)
}

func (n *openapi31Normalizer) normalizeNullableCombination(schema map[string]any, keyword string, path string, stack map[string]bool, preserveCyclicRefs bool) error {
	branches, ok := schema[keyword].([]any)
	if !ok || len(branches) == 0 {
		return fmt.Errorf("%s: %s must be a non-empty array", path, keyword)
	}

	nonNullBranches := make([]map[string]any, 0, len(branches))
	for index, branchValue := range branches {
		branchPath := fmt.Sprintf("%s.%s[%d]", path, keyword, index)
		if isNullSchemaValue(branchValue) {
			continue
		}
		normalized, err := n.normalizeSchema(branchValue, branchPath, stack, preserveCyclicRefs)
		if err != nil {
			return err
		}
		if isNullSchemaValue(normalized) {
			continue
		}
		branchMap, ok := normalized.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: branch must be a schema object", branchPath)
		}
		nonNullBranches = append(nonNullBranches, branchMap)
	}

	if len(nonNullBranches) == 0 {
		return fmt.Errorf("%s: %s has no non-null branch", path, keyword)
	}
	if len(nonNullBranches) > 1 {
		return fmt.Errorf("%s: %s with multiple non-null branches is not supported", path, keyword)
	}

	merged := cloneSchemaMap(nonNullBranches[0])
	for key, value := range schema {
		if key == "anyOf" || key == "oneOf" {
			continue
		}
		if ignored31Keywords[key] {
			continue
		}
		merged[key] = value
	}
	for key := range schema {
		delete(schema, key)
	}
	for key, value := range merged {
		schema[key] = value
	}
	return nil
}

func normalizeTypeKeyword(schema map[string]any, path string) error {
	value, exists := schema["type"]
	if !exists || value == nil {
		return nil
	}

	var typeNames []string
	switch typed := value.(type) {
	case string:
		typeNames = []string{typed}
	case []any:
		for _, item := range typed {
			name, ok := item.(string)
			if !ok {
				return fmt.Errorf("%s: type array must contain only strings", path)
			}
			typeNames = append(typeNames, name)
		}
	case []string:
		typeNames = typed
	default:
		return fmt.Errorf("%s: type must be a string or string array", path)
	}

	seen := map[string]bool{}
	nonNull := make([]string, 0, len(typeNames))
	hasNull := false
	for _, name := range typeNames {
		if name == "null" {
			hasNull = true
			continue
		}
		if name == "" {
			return fmt.Errorf("%s: type cannot be empty", path)
		}
		if !seen[name] {
			seen[name] = true
			nonNull = append(nonNull, name)
		}
	}

	if len(nonNull) == 0 {
		return fmt.Errorf("%s: type containing only null is not supported", path)
	}
	if len(nonNull) > 1 {
		return fmt.Errorf("%s: type with multiple non-null types is not supported", path)
	}
	if !hasNull && len(typeNames) == 1 && typeNames[0] == nonNull[0] {
		// 单一 string type 保持原样；数组类型统一归一为单字符串
		if _, isString := value.(string); isString {
			return nil
		}
	}
	schema["type"] = nonNull[0]
	return nil
}

func normalizeConstKeyword(schema map[string]any, path string) error {
	value, exists := schema["const"]
	if !exists {
		return nil
	}
	if _, hasEnum := schema["enum"]; hasEnum {
		return fmt.Errorf("%s: const and enum cannot be declared together", path)
	}

	constType, err := scalarConstType(value)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if constType == "integer" {
		// encoding/json decodes numbers inside []interface{} as float64; keep the exact literal for post-load restoration.
		if exact, ok := value.(ExactInteger); ok {
			schema[exactIntegerConstExtension] = string(exact)
		} else {
			schema[exactIntegerConstExtension] = fmt.Sprintf("%d", value)
		}
	}
	schema["enum"] = []any{value}
	delete(schema, "const")
	if currentType, hasType := schema["type"]; !hasType || currentType == nil || currentType == "" {
		schema["type"] = constType
	}
	return nil
}

func scalarConstType(value any) (string, error) {
	switch value.(type) {
	case string:
		return "string", nil
	case bool:
		return "boolean", nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, ExactInteger:
		return "integer", nil
	case float32, float64:
		return "number", nil
	case nil:
		return "", fmt.Errorf("const null is not supported")
	default:
		return "", fmt.Errorf("const must be a scalar value")
	}
}

func isNullSchemaValue(value any) bool {
	schema, ok := value.(map[string]any)
	if !ok {
		return false
	}
	switch typed := schema["type"].(type) {
	case string:
		return typed == "null"
	case []any:
		if len(typed) == 0 {
			return false
		}
		for _, item := range typed {
			name, ok := item.(string)
			if !ok || name != "null" {
				return false
			}
		}
		return true
	case []string:
		if len(typed) == 0 {
			return false
		}
		for _, name := range typed {
			if name != "null" {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (n *openapi31Normalizer) normalizeNestedSchemas(schema map[string]any, path string, stack map[string]bool, preserveCyclicRefs bool) error {
	if properties, ok := schema["properties"].(map[string]any); ok {
		for name, propValue := range properties {
			normalized, err := n.normalizeSchema(propValue, fmt.Sprintf("%s.properties.%s", path, name), stack, preserveCyclicRefs)
			if err != nil {
				return err
			}
			properties[name] = normalized
		}
	}
	if items, exists := schema["items"]; exists && items != nil {
		if _, isArray := items.([]any); isArray {
			return fmt.Errorf("%s: array-form items is not supported in OpenAPI 3.1", path)
		}
		normalized, err := n.normalizeSchema(items, path+".items", stack, preserveCyclicRefs)
		if err != nil {
			return err
		}
		schema["items"] = normalized
	}
	if additional, exists := schema["additionalProperties"]; exists && additional != nil {
		if _, isBool := additional.(bool); !isBool {
			normalized, err := n.normalizeSchema(additional, path+".additionalProperties", stack, preserveCyclicRefs)
			if err != nil {
				return err
			}
			schema["additionalProperties"] = normalized
		}
	}
	if allOf, ok := schema["allOf"].([]any); ok {
		for index, branch := range allOf {
			normalized, err := n.normalizeSchema(branch, fmt.Sprintf("%s.allOf[%d]", path, index), stack, preserveCyclicRefs)
			if err != nil {
				return err
			}
			allOf[index] = normalized
		}
	}
	return nil
}

func withStack(stack map[string]bool, ref string) map[string]bool {
	next := make(map[string]bool, len(stack)+1)
	for key, value := range stack {
		next[key] = value
	}
	next[ref] = true
	return next
}

func replaceSchemaMap(destination, source map[string]any) {
	cloned := cloneSchemaMap(source)
	for key := range destination {
		delete(destination, key)
	}
	for key, value := range cloned {
		destination[key] = value
	}
}

func cloneSchemaMap(source map[string]any) map[string]any {
	cloned := make(map[string]any, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

// deepCloneSchemaMap deep copies a raw schema map so merging sibling keywords
// on cyclic references cannot create Go map cycles or share mutable children.
func deepCloneSchemaMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	cloned := make(map[string]any, len(source))
	for key, value := range source {
		cloned[key] = deepCloneValue(value)
	}
	return cloned
}

func deepCloneValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return deepCloneSchemaMap(typed)
	case []any:
		cloned := make([]any, len(typed))
		for index, item := range typed {
			cloned[index] = deepCloneValue(item)
		}
		return cloned
	default:
		return value
	}
}

// restoreOpenAPI31ExactConsts restores integer const enum values after
// kin-openapi decoded the normalized document, because encoding/json turns
// numbers inside []interface{} into float64 and loses >2^53 precision.
func restoreOpenAPI31ExactConsts(doc *openapi3.T) error {
	if doc == nil {
		return nil
	}
	visited := make(map[*openapi3.Schema]bool)
	var walkSchema func(*openapi3.Schema) error
	var walkRef func(*openapi3.SchemaRef) error
	var walkContent func(openapi3.Content) error
	var walkParameter func(*openapi3.Parameter) error
	var walkResponse func(*openapi3.Response) error
	var walkOperation func(*openapi3.Operation) error

	walkRef = func(ref *openapi3.SchemaRef) error {
		if ref == nil || ref.Value == nil {
			return nil
		}
		return walkSchema(ref.Value)
	}
	walkSchema = func(schema *openapi3.Schema) error {
		if schema == nil || visited[schema] {
			return nil
		}
		visited[schema] = true
		if raw, exists := schema.Extensions[exactIntegerConstExtension]; exists {
			literal, ok := raw.(string)
			if !ok {
				return fmt.Errorf("invalid exact integer const marker %v", raw)
			}
			value, err := parseExactIntegerLiteral(literal)
			if err != nil {
				return err
			}
			schema.Enum = []any{value}
			delete(schema.Extensions, exactIntegerConstExtension)
		}
		for _, prop := range schema.Properties {
			if err := walkRef(prop); err != nil {
				return err
			}
		}
		if err := walkRef(schema.Items); err != nil {
			return err
		}
		if schema.AdditionalProperties.Schema != nil {
			if err := walkRef(schema.AdditionalProperties.Schema); err != nil {
				return err
			}
		}
		for _, refs := range [][]*openapi3.SchemaRef{schema.AllOf, schema.AnyOf, schema.OneOf} {
			for _, ref := range refs {
				if err := walkRef(ref); err != nil {
					return err
				}
			}
		}
		return walkRef(schema.Not)
	}
	walkContent = func(content openapi3.Content) error {
		for _, media := range content {
			if media == nil {
				continue
			}
			if err := walkRef(media.Schema); err != nil {
				return err
			}
		}
		return nil
	}
	walkParameter = func(param *openapi3.Parameter) error {
		if param == nil {
			return nil
		}
		if err := walkRef(param.Schema); err != nil {
			return err
		}
		return walkContent(param.Content)
	}
	walkResponse = func(response *openapi3.Response) error {
		if response == nil {
			return nil
		}
		if err := walkContent(response.Content); err != nil {
			return err
		}
		for _, header := range response.Headers {
			if header == nil || header.Value == nil {
				continue
			}
			if err := walkRef(header.Value.Schema); err != nil {
				return err
			}
			if err := walkContent(header.Value.Content); err != nil {
				return err
			}
		}
		return nil
	}
	walkOperation = func(operation *openapi3.Operation) error {
		if operation == nil {
			return nil
		}
		for _, param := range operation.Parameters {
			if param != nil {
				if err := walkParameter(param.Value); err != nil {
					return err
				}
			}
		}
		if operation.RequestBody != nil && operation.RequestBody.Value != nil {
			if err := walkContent(operation.RequestBody.Value.Content); err != nil {
				return err
			}
		}
		for _, response := range operation.Responses {
			if response != nil {
				if err := walkResponse(response.Value); err != nil {
					return err
				}
			}
		}
		return nil
	}

	for _, pathItem := range doc.Paths {
		if pathItem == nil {
			continue
		}
		for _, param := range pathItem.Parameters {
			if param != nil {
				if err := walkParameter(param.Value); err != nil {
					return err
				}
			}
		}
		for _, operation := range pathItem.Operations() {
			if err := walkOperation(operation); err != nil {
				return err
			}
		}
	}
	if doc.Components != nil {
		for _, schema := range doc.Components.Schemas {
			if err := walkRef(schema); err != nil {
				return err
			}
		}
		for _, param := range doc.Components.Parameters {
			if param != nil {
				if err := walkParameter(param.Value); err != nil {
					return err
				}
			}
		}
		for _, header := range doc.Components.Headers {
			if header == nil || header.Value == nil {
				continue
			}
			if err := walkRef(header.Value.Schema); err != nil {
				return err
			}
			if err := walkContent(header.Value.Content); err != nil {
				return err
			}
		}
		for _, body := range doc.Components.RequestBodies {
			if body != nil && body.Value != nil {
				if err := walkContent(body.Value.Content); err != nil {
					return err
				}
			}
		}
		for _, response := range doc.Components.Responses {
			if response != nil {
				if err := walkResponse(response.Value); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func parseExactIntegerLiteral(literal string) (any, error) {
	if value, err := strconv.ParseInt(literal, 10, 64); err == nil {
		return value, nil
	}
	if !strings.HasPrefix(literal, "-") {
		if value, err := strconv.ParseUint(literal, 10, 64); err == nil {
			return value, nil
		}
	}
	if _, ok := new(big.Int).SetString(literal, 10); !ok {
		return nil, fmt.Errorf("invalid exact integer const literal %q", literal)
	}
	return ExactInteger(literal), nil
}

func (n *openapi31Normalizer) sanitizeDocumentForLoader() {
	components, ok := n.root["components"].(map[string]any)
	if ok {
		if schemas, ok := components["schemas"].(map[string]any); ok {
			for name, schema := range schemas {
				schemas[name] = sanitizeSchemaValue(schema)
			}
		}
		if params, ok := components["parameters"].(map[string]any); ok {
			for _, value := range params {
				if object, ok := value.(map[string]any); ok {
					sanitizeSchemaHolder(object)
				}
			}
		}
		if headers, ok := components["headers"].(map[string]any); ok {
			for _, value := range headers {
				if object, ok := value.(map[string]any); ok {
					sanitizeSchemaHolder(object)
				}
			}
		}
		if bodies, ok := components["requestBodies"].(map[string]any); ok {
			for _, value := range bodies {
				if object, ok := value.(map[string]any); ok {
					sanitizeContentSchemas(object)
				}
			}
		}
		if responses, ok := components["responses"].(map[string]any); ok {
			for _, value := range responses {
				if object, ok := value.(map[string]any); ok {
					sanitizeContentSchemas(object)
				}
			}
		}
	}
	if paths, ok := n.root["paths"].(map[string]any); ok {
		for _, itemValue := range paths {
			if item, ok := itemValue.(map[string]any); ok {
				sanitizePathItemSchemas(item)
			}
		}
	}
}

func sanitizePathItemSchemas(item map[string]any) {
	sanitizeParameterArray(item["parameters"])
	for _, method := range []string{"get", "post", "put", "delete", "options", "head", "patch", "trace"} {
		op, ok := item[method].(map[string]any)
		if !ok {
			continue
		}
		sanitizeParameterArray(op["parameters"])
		if body, ok := op["requestBody"].(map[string]any); ok {
			sanitizeContentSchemas(body)
		}
		if responses, ok := op["responses"].(map[string]any); ok {
			for _, responseValue := range responses {
				if response, ok := responseValue.(map[string]any); ok {
					sanitizeContentSchemas(response)
					if headers, ok := response["headers"].(map[string]any); ok {
						for _, headerValue := range headers {
							if header, ok := headerValue.(map[string]any); ok {
								sanitizeSchemaHolder(header)
							}
						}
					}
				}
			}
		}
	}
}

func sanitizeParameterArray(value any) {
	list, ok := value.([]any)
	if !ok {
		return
	}
	for _, entry := range list {
		if object, ok := entry.(map[string]any); ok {
			sanitizeSchemaHolder(object)
		}
	}
}

func sanitizeSchemaHolder(object map[string]any) {
	if schema, exists := object["schema"]; exists {
		object["schema"] = sanitizeSchemaValue(schema)
	}
	sanitizeContentSchemas(object)
}

func sanitizeContentSchemas(object map[string]any) {
	content, ok := object["content"].(map[string]any)
	if !ok {
		return
	}
	for _, mediaValue := range content {
		media, ok := mediaValue.(map[string]any)
		if !ok {
			continue
		}
		if schema, exists := media["schema"]; exists {
			media["schema"] = sanitizeSchemaValue(schema)
		}
	}
}

func sanitizeSchemaValue(value any) any {
	switch typed := value.(type) {
	case bool:
		return map[string]any{}
	case map[string]any:
		for keyword := range unsupported31Keywords {
			delete(typed, keyword)
		}
		if typeValue, exists := typed["type"]; exists {
			if normalized, ok := sanitizeTypeForLoader(typeValue); ok {
				typed["type"] = normalized
			} else {
				delete(typed, "type")
			}
		}
		for _, keyword := range []string{"exclusiveMinimum", "exclusiveMaximum"} {
			if v, exists := typed[keyword]; exists {
				if _, isBool := v.(bool); !isBool {
					delete(typed, keyword)
				}
			}
		}
		if properties, ok := typed["properties"].(map[string]any); ok {
			for name, propValue := range properties {
				properties[name] = sanitizeSchemaValue(propValue)
			}
		}
		if items, exists := typed["items"]; exists && items != nil {
			if arrayItems, ok := items.([]any); ok {
				if len(arrayItems) > 0 {
					typed["items"] = sanitizeSchemaValue(arrayItems[0])
				} else {
					delete(typed, "items")
				}
			} else {
				typed["items"] = sanitizeSchemaValue(items)
			}
		}
		if additional, exists := typed["additionalProperties"]; exists && additional != nil {
			if _, isBool := additional.(bool); !isBool {
				typed["additionalProperties"] = sanitizeSchemaValue(additional)
			}
		}
		for _, combinator := range []string{"allOf", "anyOf", "oneOf", "prefixItems"} {
			if branches, ok := typed[combinator].([]any); ok {
				for index, branch := range branches {
					branches[index] = sanitizeSchemaValue(branch)
				}
			}
		}
		for _, defsKey := range []string{"$defs", "definitions"} {
			if defs, ok := typed[defsKey].(map[string]any); ok {
				for name, schema := range defs {
					defs[name] = sanitizeSchemaValue(schema)
				}
			}
		}
		return typed
	default:
		return map[string]any{}
	}
}

func sanitizeTypeForLoader(value any) (any, bool) {
	switch typed := value.(type) {
	case string:
		return typed, typed != "null"
	case []any:
		for _, item := range typed {
			if name, ok := item.(string); ok && name != "null" {
				return name, true
			}
		}
		return nil, false
	case []string:
		for _, name := range typed {
			if name != "null" {
				return name, true
			}
		}
		return nil, false
	default:
		return nil, false
	}
}
