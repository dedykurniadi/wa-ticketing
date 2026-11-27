package gateway

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// SendMedia mengirim lampiran lewat /message/sendMedia (gambar, video, dokumen)
// atau /message/sendWhatsAppAudio (audio dikirim sebagai voice note).
func (e *Evolution) SendMedia(ctx context.Context, chatJID string, up MediaUpload) (string, error) {
	if len(up.Data) == 0 {
		return "", errors.New("berkas kosong")
	}
	b64 := base64.StdEncoding.EncodeToString(up.Data)
	inst := url.PathEscape(e.instance)

	var path string
	var body map[string]any
	if up.Kind == "audio" {
		path = "/message/sendWhatsAppAudio/" + inst
		body = map[string]any{"number": chatJID, "audio": b64}
	} else {
		mediatype := up.Kind
		if mediatype != "image" && mediatype != "video" {
			mediatype = "document"
		}
		path = "/message/sendMedia/" + inst
		body = map[string]any{
			"number":    chatJID,
			"mediatype": mediatype,
			"mimetype":  up.Mime,
			"caption":   up.Caption,
			"media":     b64,
			"fileName":  up.FileName,
		}
		if len(up.Mentioned) > 0 {
			body["mentioned"] = up.Mentioned
		}
	}
	if up.Quoted != nil && up.Quoted.WAMessageID != "" {
		body["quoted"] = quotedPayload(*up.Quoted, up.QuotedText)
	}

	var out struct {
		Key struct {
			ID string `json:"id"`
		} `json:"key"`
	}
	if err := e.call(ctx, http.MethodPost, path, body, &out); err != nil {
		return "", err
	}
	return out.Key.ID, nil
}

// DownloadMedia meminta Evolution mendekripsi lampiran dan mengirimnya sebagai base64
// (POST /chat/getBase64FromMediaMessage). Evolution harus menyimpan pesan tersebut.
func (e *Evolution) DownloadMedia(ctx context.Context, key MessageKey) (*MediaFile, error) {
	body := map[string]any{
		"message": map[string]any{"key": map[string]any{
			"id": key.WAMessageID, "remoteJid": key.ChatJID, "fromMe": key.FromMe,
		}},
		"convertToMp4": false,
	}
	var out struct {
		Base64   string `json:"base64"`
		Mimetype string `json:"mimetype"`
		FileName string `json:"fileName"`
	}
	path := "/chat/getBase64FromMediaMessage/" + url.PathEscape(e.instance)
	if err := e.call(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	raw := out.Base64
	if i := strings.Index(raw, ";base64,"); i >= 0 && strings.HasPrefix(raw, "data:") {
		raw = raw[i+len(";base64,"):]
	}
	if raw == "" {
		return nil, errors.New("evolution tidak mengirim isi media")
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(raw); err != nil {
			return nil, fmt.Errorf("base64 media tidak valid: %w", err)
		}
	}
	if len(data) == 0 {
		return nil, errors.New("media kosong")
	}
	return &MediaFile{Mime: out.Mimetype, FileName: out.FileName, Data: data}, nil
}
