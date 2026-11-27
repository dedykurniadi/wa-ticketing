package gateway

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// DecodeProtoBytes mendekode payload biner dari Evolution (bisa string base64
// maupun objek indeks byte {"0": 222, "1": 158, ...}).
func DecodeProtoBytes(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			return b
		}
	}
	var m map[string]byte
	if json.Unmarshal(raw, &m) == nil && len(m) > 0 {
		out := make([]byte, len(m))
		for k, v := range m {
			idx, err := strconv.Atoi(k)
			if err == nil && idx >= 0 && idx < len(out) {
				out[idx] = v
			}
		}
		return out
	}
	return nil
}

// ExtractTargetSecret mengambil messageSecret (32 byte) dan kandidat JID pengirim
// dari kolom raw pesan asli yang tersimpan di DB.
func ExtractTargetSecret(targetRaw json.RawMessage) (secret []byte, senderJIDs []string) {
	var doc struct {
		Key struct {
			RemoteJID      string `json:"remoteJid"`
			RemoteJIDAlt   string `json:"remoteJidAlt"`
			Participant    string `json:"participant"`
			ParticipantAlt string `json:"participantAlt"`
		} `json:"key"`
		Message map[string]json.RawMessage `json:"message"`
	}
	if json.Unmarshal(targetRaw, &doc) != nil {
		return nil, nil
	}
	for _, j := range []string{doc.Key.Participant, doc.Key.ParticipantAlt, doc.Key.RemoteJID, doc.Key.RemoteJIDAlt} {
		if j != "" {
			senderJIDs = append(senderJIDs, j)
		}
	}
	msg := unwrap(doc.Message)
	rawCtx, ok := msg["messageContextInfo"]
	if !ok {
		rawCtx = doc.Message["messageContextInfo"]
	}
	if len(rawCtx) > 0 {
		var mci struct {
			MessageSecret json.RawMessage `json:"messageSecret"`
		}
		if json.Unmarshal(rawCtx, &mci) == nil {
			secret = DecodeProtoBytes(mci.MessageSecret)
		}
	}
	return secret, senderJIDs
}

type rawSecretEncryptedMessage struct {
	EncIV            json.RawMessage `json:"encIv"`
	EncPayload       json.RawMessage `json:"encPayload"`
	SecretEncType    json.RawMessage `json:"secretEncType"`
	TargetMessageKey struct {
		ID             string `json:"id"`
		FromMe         bool   `json:"fromMe"`
		RemoteJID      string `json:"remoteJid"`
		Participant    string `json:"participant"`
		ParticipantAlt string `json:"participantAlt"`
	} `json:"targetMessageKey"`
}

func isMessageEditEncType(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n == 2 // SecretEncType.MESSAGE_EDIT
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "MESSAGE_EDIT" || s == "2"
	}
	return false
}

type rawProtocolMessage struct {
	Key struct {
		ID        string `json:"id"`
		RemoteJID string `json:"remoteJid"`
	} `json:"key"`
	Type          json.RawMessage            `json:"type"`
	EditedMessage map[string]json.RawMessage `json:"editedMessage"`
}

func isProtocolEditType(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n == 14 // ProtocolMessage.Type.MESSAGE_EDIT
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "MESSAGE_EDIT" || s == "14"
	}
	return false
}

func isProtocolRevokeType(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n == 0 // ProtocolMessage.Type.REVOKE
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.EqualFold(strings.TrimSpace(s), "REVOKE") || s == "0"
	}
	return false
}

// extractRevoke mendeteksi pesan hapus (Delete for Everyone / protocolMessage REVOKE).
func extractRevoke(d upsertData) (targetWAID string, isRevoke bool) {
	if len(d.Message) == 0 {
		return "", false
	}
	msg := unwrap(d.Message)
	rawProto, ok := msg["protocolMessage"]
	if !ok {
		return "", false
	}
	var pm rawProtocolMessage
	if json.Unmarshal(rawProto, &pm) != nil || !isProtocolRevokeType(pm.Type) {
		return "", false
	}
	return pm.Key.ID, true
}

type rawReactionMessage struct {
	Key struct {
		ID        string `json:"id"`
		RemoteJID string `json:"remoteJid"`
		FromMe    bool   `json:"fromMe"`
	} `json:"key"`
	Text string `json:"text"`
}

// extractReaction mendeteksi event reactionMessage dari WhatsApp.
func extractReaction(d upsertData) (rx *MessageReaction, skip bool) {
	if len(d.Message) == 0 {
		return nil, false
	}
	msg := unwrap(d.Message)
	rawRx, ok := msg["reactionMessage"]
	if !ok {
		return nil, false
	}
	var rm rawReactionMessage
	if json.Unmarshal(rawRx, &rm) != nil || rm.Key.ID == "" {
		return nil, true
	}
	sender := "me"
	if !d.Key.FromMe {
		sender = preferPhoneJID(d.Key.Participant, d.Key.ParticipantAlt)
		if sender == "" {
			sender = preferPhoneJID(d.Key.RemoteJID, d.Key.RemoteJIDAlt)
		}
	}
	return &MessageReaction{
		TargetWAID: rm.Key.ID,
		SenderJID:  sender,
		Emoji:      strings.TrimSpace(rm.Text),
		FromMe:     d.Key.FromMe,
	}, false
}

// extractEdit mendeteksi pesan edit (baik secretEncryptedMessage maupun plain protocolMessage.editedMessage).
// skip=true berarti pesan bertipe secretEncryptedMessage yang bukan edit teks (atau tidak lengkap) harus diabaikan.
func extractEdit(d upsertData) (edit *MessageEdit, skip bool) {
	if len(d.Message) == 0 {
		return nil, false
	}
	msg := unwrap(d.Message)

	if rawSec, ok := msg["secretEncryptedMessage"]; ok {
		var sec rawSecretEncryptedMessage
		if json.Unmarshal(rawSec, &sec) != nil || !isMessageEditEncType(sec.SecretEncType) || sec.TargetMessageKey.ID == "" {
			return nil, true
		}
		iv := DecodeProtoBytes(sec.EncIV)
		pay := DecodeProtoBytes(sec.EncPayload)
		if len(iv) == 0 || len(pay) == 0 {
			return nil, true
		}
		var senders []string
		for _, j := range []string{
			d.Key.Participant, d.Key.ParticipantAlt,
			sec.TargetMessageKey.Participant, sec.TargetMessageKey.ParticipantAlt,
			d.Key.RemoteJID, d.Key.RemoteJIDAlt, sec.TargetMessageKey.RemoteJID,
		} {
			if j != "" {
				senders = append(senders, j)
			}
		}
		return &MessageEdit{
			TargetWAID: sec.TargetMessageKey.ID,
			SenderJIDs: senders,
			EncIV:      iv,
			EncPayload: pay,
		}, false
	}

	if rawProto, ok := msg["protocolMessage"]; ok {
		var pm rawProtocolMessage
		if json.Unmarshal(rawProto, &pm) == nil && (isProtocolEditType(pm.Type) || len(pm.EditedMessage) > 0) && pm.Key.ID != "" {
			if len(pm.EditedMessage) == 0 {
				return nil, true
			}
			_, body, sk := extractContent(pm.EditedMessage, "")
			if sk {
				return nil, true
			}
			return &MessageEdit{
				TargetWAID:    pm.Key.ID,
				Body:          body,
				HasBody:       true,
				MentionedJIDs: extractMentionedJIDs(upsertData{Message: pm.EditedMessage}),
			}, false
		}
	}

	return nil, false
}

// ParseSecretEdit mem-parse ulang kolom raw pesan secretEncryptedMessage yang sudah tersimpan di DB.
func ParseSecretEdit(raw json.RawMessage) (chatJID string, sentAt time.Time, edit *MessageEdit, ok bool) {
	var d upsertData
	if json.Unmarshal(raw, &d) != nil {
		return "", time.Time{}, nil, false
	}
	chatJID = preferPhoneJID(d.Key.RemoteJID, d.Key.RemoteJIDAlt)
	if _, valid := classifyJID(chatJID); !valid {
		return "", time.Time{}, nil, false
	}
	ed, skip := extractEdit(d)
	if skip || ed == nil {
		return "", time.Time{}, nil, false
	}
	return chatJID, toTime(int64(d.MessageTimestamp)), ed, true
}

func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}

// DecryptSecretEdit mendekripsi payload secretEncryptedMessage (MESSAGE_EDIT)
// menggunakan messageSecret milik pesan asli dan mengembalikan teks + mentioned_jids terbaru.
func DecryptSecretEdit(secret []byte, targetJIDs []string, edit *MessageEdit) (body string, mentionedJIDs []string, err error) {
	if edit == nil {
		return "", nil, errors.New("edit nil")
	}
	if edit.HasBody {
		return edit.Body, edit.MentionedJIDs, nil
	}
	if len(secret) == 0 || len(edit.EncIV) == 0 || len(edit.EncPayload) == 0 || edit.TargetWAID == "" {
		return "", nil, errors.New("data dekripsi edit tidak lengkap")
	}

	uniq := func(in []string) []string {
		seen := make(map[string]bool, len(in))
		out := make([]string, 0, len(in))
		for _, s := range in {
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		return out
	}
	creators := uniq(append(append([]string{}, targetJIDs...), edit.SenderJIDs...))
	senders := uniq(append(append([]string{}, edit.SenderJIDs...), targetJIDs...))

	prk := hmacSHA256(make([]byte, 32), secret)
	for _, creator := range creators {
		for _, voter := range senders {
			sign := make([]byte, 0, len(edit.TargetWAID)+len(creator)+len(voter)+13)
			sign = append(sign, edit.TargetWAID...)
			sign = append(sign, creator...)
			sign = append(sign, voter...)
			sign = append(sign, "Message Edit"...)
			sign = append(sign, 1)

			decKey := hmacSHA256(prk, sign)
			blk, err := aes.NewCipher(decKey)
			if err != nil {
				continue
			}
			gcm, err := cipher.NewGCM(blk)
			if err != nil {
				continue
			}
			pt, err := gcm.Open(nil, edit.EncIV, edit.EncPayload, nil)
			if err == nil {
				b, m := parseProtoMessageEdit(pt)
				return b, m, nil
			}
		}
	}
	return "", nil, fmt.Errorf("gagal dekripsi secretEncryptedMessage untuk %s", edit.TargetWAID)
}

type protoField struct {
	num   uint64
	wire  uint64
	varint uint64
	bytes []byte
}

func scanProtoFields(b []byte) []protoField {
	var out []protoField
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		b = b[n:]
		num, wire := tag>>3, tag&0x7
		f := protoField{num: num, wire: wire}
		switch wire {
		case 0: // varint
			v, m := binary.Uvarint(b)
			if m <= 0 {
				return out
			}
			f.varint = v
			b = b[m:]
		case 1: // 64-bit
			if len(b) < 8 {
				return out
			}
			b = b[8:]
		case 2: // length-delimited
			ln, m := binary.Uvarint(b)
			if m <= 0 || int(ln) > len(b[m:]) {
				return out
			}
			b = b[m:]
			f.bytes = b[:int(ln)]
			b = b[int(ln):]
		case 5: // 32-bit
			if len(b) < 4 {
				return out
			}
			b = b[4:]
		default:
			return out
		}
		out = append(out, f)
	}
	return out
}

func parseProtoContextMentions(b []byte) []string {
	var out []string
	seen := make(map[string]bool)
	for _, f := range scanProtoFields(b) {
		if f.wire == 2 && f.num == 15 { // ContextInfo.mentionedJid
			j := strings.TrimSpace(string(f.bytes))
			if j != "" && !seen[j] {
				seen[j] = true
				out = append(out, j)
			}
		}
	}
	return out
}

func parseProtoMessageEdit(pt []byte) (body string, mentioned []string) {
	return walkProtoMessage(pt, 0)
}

func walkProtoMessage(b []byte, depth int) (body string, mentioned []string) {
	if depth > 4 {
		return "", nil
	}
	fields := scanProtoFields(b)
	for _, f := range fields {
		if f.wire != 2 {
			continue
		}
		switch f.num {
		case 12: // protocolMessage
			for _, pf := range scanProtoFields(f.bytes) {
				if pf.wire == 2 && pf.num == 14 { // editedMessage
					return walkProtoMessage(pf.bytes, depth+1)
				}
			}
		case 37, 40, 53, 55: // viewOnceMessage, ephemeralMessage, documentWithCaptionMessage, viewOnceMessageV2
			for _, wf := range scanProtoFields(f.bytes) {
				if wf.wire == 2 && wf.num == 1 {
					return walkProtoMessage(wf.bytes, depth+1)
				}
			}
		case 1: // conversation
			if utf8.Valid(f.bytes) {
				body = string(f.bytes)
			}
		case 6: // extendedTextMessage
			for _, ef := range scanProtoFields(f.bytes) {
				if ef.wire != 2 {
					continue
				}
				switch ef.num {
				case 1:
					if utf8.Valid(ef.bytes) {
						body = string(ef.bytes)
					}
				case 17:
					mentioned = parseProtoContextMentions(ef.bytes)
				}
			}
		case 3: // imageMessage
			for _, imf := range scanProtoFields(f.bytes) {
				if imf.wire != 2 {
					continue
				}
				switch imf.num {
				case 3:
					if body == "" && utf8.Valid(imf.bytes) {
						body = string(imf.bytes)
					}
				case 17:
					if len(mentioned) == 0 {
						mentioned = parseProtoContextMentions(imf.bytes)
					}
				}
			}
		case 9: // videoMessage
			for _, vf := range scanProtoFields(f.bytes) {
				if vf.wire != 2 {
					continue
				}
				switch vf.num {
				case 7:
					if body == "" && utf8.Valid(vf.bytes) {
						body = string(vf.bytes)
					}
				case 17:
					if len(mentioned) == 0 {
						mentioned = parseProtoContextMentions(vf.bytes)
					}
				}
			}
		}
	}
	return body, mentioned
}
