package api

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"wa-ticketing/internal/model"
)

var typeLabels = map[string]string{
	"image":        "gambar",
	"video":        "video",
	"audio":        "voice note/audio",
	"document":     "dokumen",
	"sticker":      "stiker",
	"location":     "lokasi",
	"contact":      "kontak",
	"poll":         "polling",
	"albumMessage": "album media",
}

func numberOf(jid string) string {
	if i := strings.IndexByte(jid, '@'); i > 0 {
		return jid[:i]
	}
	return jid
}

func senderLabel(chat model.Chat, m model.Message) string {
	if m.FromMe {
		if m.AgentName != "" {
			return m.AgentName + " (kami)"
		}
		return "Kami"
	}
	switch {
	case m.SenderName != "":
		return m.SenderName
	case m.SenderJID != "":
		return numberOf(m.SenderJID)
	case chat.Name != "":
		return chat.Name
	}
	return "Pelanggan"
}

var mentionRe = regexp.MustCompile(`@(\d+)`)

func resolveMentionsText(body string, mentions map[string]string) string {
	if len(mentions) == 0 || !strings.ContainsRune(body, '@') {
		return body
	}
	return mentionRe.ReplaceAllStringFunc(body, func(tok string) string {
		if name, ok := mentions[tok[1:]]; ok && name != "" {
			return "@" + name
		}
		return tok
	})
}

func formatTypeAndBody(msgType, body string) string {
	if msgType == "text" || msgType == "" {
		return body
	}
	label, ok := typeLabels[msgType]
	if !ok {
		label = msgType
	}
	if body == "" {
		return "[" + label + "]"
	}
	return "[" + label + "] " + body
}

func messageText(m model.Message) string {
	text := formatTypeAndBody(m.Type, resolveMentionsText(strings.TrimSpace(m.Body), m.Mentions))
	if m.Reply == nil {
		return text
	}
	replyMentions := m.Reply.Mentions
	if len(replyMentions) == 0 {
		replyMentions = m.Mentions
	}
	qText := formatTypeAndBody(m.Reply.Type, resolveMentionsText(strings.TrimSpace(m.Reply.Body), replyMentions))
	if qText == "" {
		return text
	}
	who := m.Reply.Sender
	if who == "" {
		who = "Pesan"
	}
	quote := "> " + who + ": " + strings.ReplaceAll(qText, "\n", " ")
	if text == "" {
		return quote
	}
	return quote + "\n" + text
}

// FormatTranscript membuat teks percakapan polos untuk dibaca manusia atau dianalisa AI.
// to bersifat eksklusif (awal hari berikutnya), seperti di MessageQuery.
func FormatTranscript(chat model.Chat, msgs []model.Message, from, to *time.Time, loc *time.Location, truncated bool) string {
	var b strings.Builder
	title := chat.Name
	if title == "" {
		title = numberOf(chat.JID)
	}
	kind := "personal"
	if chat.Type == "group" {
		kind = "grup"
	}
	fmt.Fprintf(&b, "Chat: %s (%s, %s)\n", title, kind, numberOf(chat.JID))

	start, end := "awal", "sekarang"
	if from != nil {
		start = from.In(loc).Format("2006-01-02")
	}
	if to != nil {
		end = to.In(loc).AddDate(0, 0, -1).Format("2006-01-02")
	}
	fmt.Fprintf(&b, "Periode: %s s/d %s\nZona waktu: %s\nJumlah pesan: %d\n\n", start, end, loc, len(msgs))

	for _, m := range msgs {
		text := strings.ReplaceAll(messageText(m), "\n", "\n    ")
		fmt.Fprintf(&b, "[%s] %s: %s\n", m.SentAt.In(loc).Format("2006-01-02 15:04"), senderLabel(chat, m), text)
	}
	if truncated {
		b.WriteString("\n(dipotong: masih ada pesan lain di periode ini, persempit rentang tanggal)\n")
	}
	return b.String()
}
