package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// InstanceInfo menyimpan informasi satu akun WhatsApp di Evolution API.
type InstanceInfo struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	ConnectionStatus string `json:"connection_status"` // "open", "close", "connecting"
	OwnerJID         string `json:"owner_jid"`
	ProfileName      string `json:"profile_name"`
	ProfilePicURL    string `json:"profile_pic_url"`
	Integration      string `json:"integration"`
	IsActive         bool   `json:"is_active"`
}

// QRCodeResult menyimpan hasil QR code untuk discan oleh HP WA.
type QRCodeResult struct {
	PairingCode string `json:"pairing_code,omitempty"`
	Code        string `json:"code,omitempty"`
	Base64      string `json:"base64,omitempty"`
	Count       int    `json:"count,omitempty"`
}

var instanceMu sync.RWMutex

// ActiveInstance mengembalikan nama instance WhatsApp yang sedang aktif digunakan WATI.
func (e *Evolution) ActiveInstance() string {
	instanceMu.RLock()
	defer instanceMu.RUnlock()
	return e.instance
}

// SetActiveInstance mengubah instance WhatsApp aktif di runtime.
func (e *Evolution) SetActiveInstance(name string) {
	instanceMu.Lock()
	defer instanceMu.Unlock()
	e.instance = strings.TrimSpace(name)
}

func (e *Evolution) rawCall(ctx context.Context, method, path string, body any, out any) error {
	if e.baseURL == "" {
		return errors.New("evolution belum dikonfigurasi (EVOLUTION_BASE_URL)")
	}
	var b []byte
	var err error
	if body != nil {
		b, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, e.baseURL+path, strings.NewReader(string(b)))
	if err != nil {
		return err
	}
	req.Header.Set("apikey", e.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("panggil evolution %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var buf [512]byte
		n, _ := resp.Body.Read(buf[:])
		return fmt.Errorf("evolution membalas %d untuk %s: %s", resp.StatusCode, path, strings.TrimSpace(string(buf[:n])))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// FetchInstances mengambil semua instance yang ada di Evolution API.
func (e *Evolution) FetchInstances(ctx context.Context) ([]InstanceInfo, error) {
	var raw []struct {
		ID               string `json:"id"`
		Name             string `json:"name"`
		ConnectionStatus string `json:"connectionStatus"`
		OwnerJID         string `json:"ownerJid"`
		ProfileName      string `json:"profileName"`
		ProfilePicURL    string `json:"profilePicUrl"`
		Integration      string `json:"integration"`
	}
	if err := e.rawCall(ctx, http.MethodGet, "/instance/fetchInstances", nil, &raw); err != nil {
		return nil, err
	}
	active := e.ActiveInstance()
	out := make([]InstanceInfo, 0, len(raw))
	for _, it := range raw {
		out = append(out, InstanceInfo{
			ID:               it.ID,
			Name:             it.Name,
			ConnectionStatus: it.ConnectionStatus,
			OwnerJID:         it.OwnerJID,
			ProfileName:      it.ProfileName,
			ProfilePicURL:    it.ProfilePicURL,
			Integration:      it.Integration,
			IsActive:         strings.EqualFold(it.Name, active),
		})
	}
	return out, nil
}

// CreateInstance membuat instance baru di Evolution API dan langsung meminta QR code.
func (e *Evolution) CreateInstance(ctx context.Context, name string) (*QRCodeResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("nama instance tidak boleh kosong")
	}
	payload := map[string]any{
		"instanceName": name,
		"qrcode":       true,
		"integration":  "WHATSAPP-BAILEYS",
	}
	var res struct {
		Instance struct {
			InstanceName string `json:"instanceName"`
			Status       string `json:"status"`
		} `json:"instance"`
		QRCode *struct {
			PairingCode *string `json:"pairingCode"`
			Code        string  `json:"code"`
			Base64      string  `json:"base64"`
			Count       int     `json:"count"`
		} `json:"qrcode"`
	}
	if err := e.rawCall(ctx, http.MethodPost, "/instance/create", payload, &res); err != nil {
		return nil, err
	}
	out := &QRCodeResult{}
	if res.QRCode != nil {
		out.Code = res.QRCode.Code
		out.Base64 = res.QRCode.Base64
		out.Count = res.QRCode.Count
		if res.QRCode.PairingCode != nil {
			out.PairingCode = *res.QRCode.PairingCode
		}
	}
	return out, nil
}

// ConnectInstance meminta QR code / pairing code untuk instance yang sudah dibuat.
func (e *Evolution) ConnectInstance(ctx context.Context, name string) (*QRCodeResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("nama instance tidak boleh kosong")
	}
	var res struct {
		Instance struct {
			InstanceName string `json:"instanceName"`
			State        string `json:"state"`
		} `json:"instance"`
		PairingCode *string `json:"pairingCode"`
		Code        string  `json:"code"`
		Base64      string  `json:"base64"`
		Count       int     `json:"count"`
	}
	path := "/instance/connect/" + url.PathEscape(name)
	if err := e.rawCall(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	out := &QRCodeResult{
		Code:   res.Code,
		Base64: res.Base64,
		Count:  res.Count,
	}
	if res.PairingCode != nil {
		out.PairingCode = *res.PairingCode
	}
	return out, nil
}

// ConnectionState mengecek status koneksi ("open", "close", "connecting").
func (e *Evolution) ConnectionState(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = e.ActiveInstance()
	}
	if name == "" {
		return "close", errors.New("nama instance belum ditentukan")
	}
	var res struct {
		Instance struct {
			InstanceName string `json:"instanceName"`
			State        string `json:"state"`
		} `json:"instance"`
	}
	path := "/instance/connectionState/" + url.PathEscape(name)
	if err := e.rawCall(ctx, http.MethodGet, path, nil, &res); err != nil {
		return "close", err
	}
	return res.Instance.State, nil
}

// ConfigureWebhook mengatur webhook Evolution ke endpoint WATI secara otomatis.
func (e *Evolution) ConfigureWebhook(ctx context.Context, name, webhookURL, webhookSecret string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		name = e.ActiveInstance()
	}
	if name == "" {
		return errors.New("nama instance belum ditentukan")
	}

	targetURL := strings.TrimSpace(webhookURL)
	if webhookSecret != "" && !strings.Contains(targetURL, "token=") {
		delim := "?"
		if strings.Contains(targetURL, "?") {
			delim = "&"
		}
		targetURL = fmt.Sprintf("%s%stoken=%s", targetURL, delim, url.QueryEscape(webhookSecret))
	}

	payload := map[string]any{
		"webhook": map[string]any{
			"enabled":         true,
			"url":             targetURL,
			"byEvents":        false,
			"webhookByEvents": false,
			"headers": map[string]string{
				"X-Webhook-Secret": webhookSecret,
			},
			"events": []string{
				"MESSAGES_UPSERT",
				"MESSAGES_UPDATE",
				"MESSAGES_DELETE",
				"CHATS_UPDATE",
				"GROUPS_UPSERT",
				"GROUP_UPDATE",
				"GROUP_PARTICIPANTS_UPDATE",
				"CONTACTS_UPSERT",
				"CONTACTS_UPDATE",
				"CONNECTION_UPDATE",
			},
		},
	}
	path := "/webhook/set/" + url.PathEscape(name)
	return e.rawCall(ctx, http.MethodPost, path, payload, nil)
}

// LogoutInstance memutuskan koneksi WhatsApp pada instance tersebut.
func (e *Evolution) LogoutInstance(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		name = e.ActiveInstance()
	}
	if name == "" {
		return errors.New("nama instance belum ditentukan")
	}
	path := "/instance/logout/" + url.PathEscape(name)
	return e.rawCall(ctx, http.MethodDelete, path, nil, nil)
}

// DeleteInstance menghapus instance dari Evolution API.
func (e *Evolution) DeleteInstance(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("nama instance belum ditentukan")
	}
	path := "/instance/delete/" + url.PathEscape(name)
	return e.rawCall(ctx, http.MethodDelete, path, nil, nil)
}
