package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"wa-ticketing/internal/gateway"
	"wa-ticketing/internal/model"
)

func TestWhatsAppInstanceEndpointsCheckEvolution(t *testing.T) {
	s := &Server{}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/admin/whatsapp/instances", nil)
	s.handleListWhatsAppInstances(w, r, &model.Agent{Role: model.RoleAdmin})

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503 when Evolution is nil, got %d", w.Code)
	}
}

func TestWhatsAppInstanceEndpointsWithMockEvolution(t *testing.T) {
	mockEvo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/instance/fetchInstances":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"name":             "test-cs",
					"connectionStatus": "open",
					"ownerJid":         "628123456@s.whatsapp.net",
					"profileName":      "Test Support",
				},
			})
		case "/instance/create":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instance": map[string]any{"instanceName": "new-cs", "status": "created"},
				"qrcode": map[string]any{
					"base64": "data:image/png;base64,mockqr",
					"code":   "mockcode",
				},
			})
		case "/webhook/set/new-cs":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "SUCCESS"})
		case "/instance/connectionState/test-cs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instance": map[string]any{"instanceName": "test-cs", "state": "open"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockEvo.Close()

	gw := gateway.NewEvolution(mockEvo.URL, "mock-key", "test-cs")
	s := &Server{
		Evolution:     gw,
		WebhookURL:    "http://wati:8080/webhook/evolution",
		WebhookSecret: "secret",
	}

	// 1. List instances
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/admin/whatsapp/instances", nil)
	s.handleListWhatsAppInstances(w, r, &model.Agent{Role: model.RoleAdmin})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var listRes struct {
		Instances      []gateway.InstanceInfo `json:"instances"`
		ActiveInstance string                 `json:"active_instance"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listRes); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if len(listRes.Instances) != 1 || listRes.Instances[0].Name != "test-cs" {
		t.Errorf("expected 1 instance named test-cs, got %+v", listRes.Instances)
	}

	// 2. Status
	wStatus := httptest.NewRecorder()
	rStatus := httptest.NewRequest(http.MethodGet, "/api/admin/whatsapp/instances/test-cs/status", nil)
	rStatus.SetPathValue("name", "test-cs")
	s.handleGetWhatsAppInstanceStatus(wStatus, rStatus, &model.Agent{Role: model.RoleAdmin})
	if wStatus.Code != http.StatusOK {
		t.Fatalf("expected 200 for status, got %d: %s", wStatus.Code, wStatus.Body.String())
	}
}
