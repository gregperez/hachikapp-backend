package docs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOpenAPIContract(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), ".."))
	raw, err := os.ReadFile(filepath.Join(root, "docs", "swagger.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}

	basePath, _ := doc["basePath"].(string)
	if basePath != "/" && basePath != "" {
		t.Fatalf("basePath=%q want /", basePath)
	}

	secDefs, _ := doc["securityDefinitions"].(map[string]any)
	if _, ok := secDefs["BearerAuth"]; !ok {
		t.Fatalf("missing BearerAuth securityDefinitions: %#v", secDefs)
	}
	if _, ok := secDefs["ApiKeyAuth"]; ok {
		t.Fatal("ApiKeyAuth must not be present")
	}

	paths, _ := doc["paths"].(map[string]any)
	required := []string{
		"/v1/auth/login",
		"/v1/auth/refresh-token",
		"/v1/auth/logout",
		"/v1/auth/oidc/google/login",
		"/v1/auth/oidc/google/callback",
		"/v1/auth/oidc/google/exchange",
		"/v1/auth/oidc/google/link",
		"/v1/auth/oidc/google",
		"/v1/users",
		"/v1/users/{id}",
		"/v1/users/me",
		"/v1/users/me/sessions",
		"/v1/users/me/sessions/{familyId}",
		"/v1/audit-events",
		"/v1/settings",
		"/v1/settings/public",
		"/v1/roles",
		"/v1/roles/{id}",
		"/v1/roles/{id}/change-status",
		"/v1/public/tags/{code}",
		"/v1/public/tags/{code}/photo",
		"/v1/public/tags/{code}/scans",
		"/v1/public/scans/{scanId}/messages",
		"/v1/public/scans/{scanId}/contact",
		"/v1/pets/{id}/vaccines",
		"/v1/pets/{id}/vaccines/{vid}",
		"/v1/pets/{id}/vaccines/{vid}/photo",
		"/v1/pets/{id}/vaccines/{vid}/certificate",
		"/v1/pets/{id}/vaccines/{vid}/calendar.ics",
		"/v1/pets/{id}/dewormings",
		"/v1/pets/{id}/dewormings/{did}",
		"/v1/pets/{id}/dewormings/{did}/photo",
		"/v1/pets/{id}/dewormings/{did}/calendar.ics",
		"/v1/shared/pets/{id}/dewormings",
		"/v1/shared/pets/{id}/dewormings/{did}",
		"/v1/shared/pets/{id}/dewormings/{did}/photo",
		"/v1/pets/{id}/history",
		"/v1/pets/{id}/consultations",
		"/v1/pets/{id}/consultations/{cid}",
		"/v1/pets/{id}/consultations/{cid}/attachments",
		"/v1/pets/{id}/consultations/{cid}/attachments/{aid}",
		"/v1/shared/pets/{id}/history",
		"/v1/shared/pets/{id}/consultations",
		"/v1/shared/pets/{id}/consultations/{cid}",
		"/v1/shared/pets/{id}/consultations/{cid}/attachments",
		"/v1/shared/pets/{id}/consultations/{cid}/attachments/{aid}",
		"/v1/pets/{id}/tags",
		"/v1/pets/{id}/tags/{tagId}/disable",
		"/v1/pets/{id}/scans",
		"/v1/tags/{code}/activate",
		"/v1/notifications",
		"/v1/notifications/unread-count",
		"/v1/notifications/{id}/read",
		"/v1/notifications/read-all",
		"/v1/public/scans/{scanId}/location",
		"/v1/admin/tag-batches",
		"/v1/admin/tag-batches/{id}/codes.csv",
		"/v1/public/config",
		"/v1/auth/signup",
		"/v1/auth/verify-email",
		"/v1/auth/resend-verification",
		"/v1/auth/forgot-password",
		"/v1/auth/reset-password",
	}
	for _, p := range required {
		if _, ok := paths[p]; !ok {
			t.Fatalf("missing path %s", p)
		}
	}
	// Dewormings have no certificate.
	for p := range paths {
		if strings.Contains(p, "/dewormings/") && strings.HasSuffix(p, "/certificate") {
			t.Fatalf("deworming certificate path %s must not exist", p)
		}
	}

	// Attachments upload as multipart (201); the vet's consultation and
	// history schemas carry no owner-only data.
	upload, _ := paths["/v1/pets/{id}/consultations/{cid}/attachments"].(map[string]any)
	post, _ := upload["post"].(map[string]any)
	consumes, _ := post["consumes"].([]any)
	responses, _ := post["responses"].(map[string]any)
	if len(consumes) != 1 || consumes[0] != "multipart/form-data" || responses["201"] == nil {
		t.Fatalf("attachment upload: consumes=%v responses=%v", consumes, responses)
	}
	schemas, _ := doc["definitions"].(map[string]any)
	vetSchemas := 0
	for name, defAny := range schemas {
		if !strings.Contains(name, "outputs_shared.") || (!strings.Contains(name, "Consultation") && !strings.Contains(name, "History")) {
			continue
		}
		vetSchemas++
		def, _ := defAny.(map[string]any)
		props, _ := def["properties"].(map[string]any)
		for _, private := range []string{"petId", "ownerId", "recordedBy", "locked", "deletable", "address", "comuna", "phone"} {
			if _, ok := props[private]; ok {
				t.Fatalf("vet schema %s exposes %s", name, private)
			}
		}
	}
	if vetSchemas != 4 {
		t.Fatalf("vet consultation and history schemas=%d want 4", vetSchemas)
	}

	publicNoAuth := map[string]bool{
		"post /v1/auth/login":                     true,
		"post /v1/auth/refresh-token":             true,
		"post /v1/auth/logout":                    true,
		"get /v1/auth/oidc/google/login":          true,
		"get /v1/auth/oidc/google/callback":       true,
		"post /v1/auth/oidc/google/exchange":      true,
		"get /v1/settings/public":                 true,
		"get /v1/public/tags/{code}":              true,
		"get /v1/public/tags/{code}/photo":        true,
		"post /v1/public/tags/{code}/scans":       true,
		"post /v1/public/scans/{scanId}/messages": true,
		"post /v1/public/scans/{scanId}/contact":  true,
		"get /v1/public/config":                   true,
		"post /v1/auth/signup":                    true,
		"post /v1/auth/verify-email":              true,
		"post /v1/auth/resend-verification":       true,
		"post /v1/auth/forgot-password":           true,
		"post /v1/auth/reset-password":            true,
	}
	for path, methods := range paths {
		methodMap, _ := methods.(map[string]any)
		for method, opAny := range methodMap {
			op, _ := opAny.(map[string]any)
			key := strings.ToLower(method) + " " + path
			hasBearer := false
			if sec, ok := op["security"].([]any); ok {
				for _, s := range sec {
					m, _ := s.(map[string]any)
					if _, ok := m["BearerAuth"]; ok {
						hasBearer = true
					}
				}
			}
			if publicNoAuth[key] {
				if hasBearer {
					t.Fatalf("public route %s must not require BearerAuth", key)
				}
				continue
			}
			if strings.HasPrefix(path, "/v1/users") || strings.HasPrefix(path, "/v1/roles") ||
				strings.HasPrefix(path, "/v1/audit-events") || strings.HasPrefix(path, "/v1/settings") ||
				strings.HasPrefix(path, "/v1/pets") || strings.HasPrefix(path, "/v1/tags") ||
				strings.HasPrefix(path, "/v1/admin") ||
				key == "post /v1/auth/oidc/google/link" || key == "delete /v1/auth/oidc/google" {
				if !hasBearer {
					t.Fatalf("private route %s missing BearerAuth", key)
				}
			}
		}
	}

	defs, _ := doc["definitions"].(map[string]any)
	for name, defAny := range defs {
		def, _ := defAny.(map[string]any)
		props, _ := def["properties"].(map[string]any)
		if _, ok := props["password"]; !ok {
			continue
		}
		// password allowed only on request DTOs, never on response models.
		lname := strings.ToLower(name)
		if strings.Contains(lname, "response") || strings.Contains(lname, "userresponse") ||
			strings.Contains(lname, "pageresponse") || strings.Contains(lname, "authdto") {
			t.Fatalf("response schema %s exposes password", name)
		}
	}

	// The public profile schema never documents private owner data.
	for name, defAny := range defs {
		if !strings.Contains(name, "PublicTagViewResponse") && !strings.Contains(name, "PublicProfileResponse") {
			continue
		}
		def, _ := defAny.(map[string]any)
		props, _ := def["properties"].(map[string]any)
		for _, private := range []string{"phone", "phoneAlt", "address", "chipNumber", "fullName", "owner", "secondOwner"} {
			if _, ok := props[private]; ok {
				t.Fatalf("public schema %s exposes %s", name, private)
			}
		}
	}

	// RoleDto must not be empty.
	for name, defAny := range defs {
		if !strings.HasSuffix(name, "RoleDto") && !strings.Contains(name, "dto.RoleDto") {
			continue
		}
		def, _ := defAny.(map[string]any)
		props, _ := def["properties"].(map[string]any)
		if len(props) == 0 {
			t.Fatalf("RoleDto schema empty: %s", name)
		}
	}
}
