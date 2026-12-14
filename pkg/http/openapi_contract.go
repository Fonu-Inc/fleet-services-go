package httpx

import (
	"strconv"
	"strings"
)

const errorResponseRef = "#/components/schemas/ErrorResponse"

func errorResponseSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"status":     map[string]any{"type": "boolean", "enum": []bool{false}},
			"message":    map[string]any{"type": "string", "description": "The one line a client shows, e.g. job not found."},
			"error":      map[string]any{"type": "string", "description": "HTTP status text, e.g. Not Found."},
			"statusCode": map[string]any{"type": "integer"},
			"errors":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Every problem, when there is more than one."},
		},
		"required": []string{"status", "message", "error", "statusCode"},
	}
}

func envelopeSchema(data map[string]any) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"status":  map[string]any{"type": "boolean", "enum": []bool{true}},
			"message": map[string]any{"type": "string"},
			"data":    data,
		},
		"required": []string{"status", "message", "data"},
	}
}

// ApplyContract wraps every documented 2xx JSON body in the envelope and every
// error in ErrorResponse, so no spec can document another shape. Docs routes are left alone.
func ApplyContract(spec map[string]any) map[string]any {
	schemas := componentSchemas(spec)
	schemas["ErrorResponse"] = errorResponseSchema()
	eachAPIResponse(spec, func(_, _, _ string, status int, body map[string]any) {
		switch {
		case status >= 400:
			setJSONSchema(body, map[string]any{"$ref": errorResponseRef})
		case status >= 200 && status < 300:
			if schema := jsonSchema(body); schema != nil && !isEnvelope(schema, schemas) {
				setJSONSchema(body, envelopeSchema(schema))
			}
		}
	})
	return spec
}

func ContractViolations(spec map[string]any) []string {
	schemas := componentSchemas(spec)
	var violations []string
	eachAPIResponse(spec, func(path, method, code string, status int, body map[string]any) {
		schema := jsonSchema(body)
		problem := ""
		switch {
		case status >= 400 && (schema == nil || schema["$ref"] != errorResponseRef):
			problem = "error is not ErrorResponse"
		case status >= 200 && status < 300 && schema != nil && !isEnvelope(schema, schemas):
			problem = "success is not enveloped"
		}
		if problem != "" {
			violations = append(violations, method+" "+path+" "+code+": "+problem)
		}
	})
	return violations
}

func eachAPIResponse(spec map[string]any, visit func(path, method, code string, status int, body map[string]any)) {
	paths, _ := spec["paths"].(map[string]any)
	for path, item := range paths {
		if strings.Contains(path, "/docs") {
			continue
		}
		operations, _ := item.(map[string]any)
		for method, operation := range operations {
			op, _ := operation.(map[string]any)
			responses, _ := op["responses"].(map[string]any)
			for code, response := range responses {
				status, err := strconv.Atoi(code)
				body, ok := response.(map[string]any)
				if err == nil && ok {
					visit(path, method, code, status, body)
				}
			}
		}
	}
}

func isEnvelope(schema map[string]any, schemas map[string]any) bool {
	if ref, ok := schema["$ref"].(string); ok {
		resolved, _ := schemas[strings.TrimPrefix(ref, "#/components/schemas/")].(map[string]any)
		return resolved != nil && isEnvelope(resolved, schemas)
	}
	properties, _ := schema["properties"].(map[string]any)
	status, _ := properties["status"].(map[string]any)
	_, hasData := properties["data"]
	return status["type"] == "boolean" && hasData
}

func jsonSchema(response map[string]any) map[string]any {
	content, _ := response["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	schema, _ := media["schema"].(map[string]any)
	return schema
}

func setJSONSchema(response map[string]any, schema map[string]any) {
	content, _ := response["content"].(map[string]any)
	if content == nil {
		content = map[string]any{}
		response["content"] = content
	}
	content["application/json"] = map[string]any{"schema": schema}
}

func componentSchemas(spec map[string]any) map[string]any {
	components, _ := spec["components"].(map[string]any)
	if components == nil {
		components = map[string]any{}
		spec["components"] = components
	}
	schemas, _ := components["schemas"].(map[string]any)
	if schemas == nil {
		schemas = map[string]any{}
		components["schemas"] = schemas
	}
	return schemas
}
