package mail

import (
	"bytes"
	"io"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // Register MIME charset decoders.
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
)

type object = map[string]any

// Address is an email address and optional display name.
type Address struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
}

func addresses(h mail.Header, key string) []Address {
	list, _ := h.AddressList(key)
	out := []Address{}
	for _, a := range list {
		out = append(out, Address{a.Address, a.Name})
	}
	return out
}

// Part is a decoded attachment and its MIME type.
type Part struct {
	MIME string
	Data []byte
}

func plain(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	skip := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(b.String())
		case html.StartTagToken:
			name, _ := z.TagName()
			skip = string(name) == "style" || string(name) == "script"
		case html.EndTagToken:
			skip = false
		case html.TextToken:
			if !skip {
				b.Write(z.Text())
				b.WriteByte(' ')
			}
		}
	}
}

// Parse decodes MIME content and returns the provider message fields and attachments.
func Parse(raw []byte) (map[string]any, []Part, error) {
	entity, err := message.Read(bytes.NewReader(raw))
	if entity == nil {
		return nil, nil, err
	}
	partial := err != nil
	unreliableBody := partial
	reader := mail.NewReader(entity)
	defer reader.Close()
	h := reader.Header
	subject, _ := h.Subject()
	mid := h.Get("Message-ID")
	refs := strings.Fields(h.Get("References"))
	if len(refs) == 0 && h.Get("In-Reply-To") != "" {
		refs = strings.Fields(h.Get("In-Reply-To"))
	}
	var sender *Address
	if list := addresses(h, "From"); len(list) > 0 {
		sender = &list[0]
	}
	parts := []Part{}
	meta := []object{}
	var text, body string
	for {
		p, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			partial = true
			if p == nil {
				unreliableBody = true
				break
			}
			if _, inline := p.Header.(*mail.InlineHeader); inline {
				unreliableBody = true
			}
			// A part with an unknown charset can still be read. Never
			// treat unrecognized transfer encoding as decoded content.
			if !message.IsUnknownCharset(err) {
				continue
			}
		}
		_, inline := p.Header.(*mail.InlineHeader)
		data, err := io.ReadAll(p.Body)
		if err != nil {
			partial = true
			unreliableBody = unreliableBody || inline
			continue
		}
		header := mail.HeaderFromMap(map[string][]string{"Content-Type": {p.Header.Get("Content-Type")}, "Content-Disposition": {p.Header.Get("Content-Disposition")}})
		typ, _, _ := header.ContentType()
		switch {
		case inline && typ == "text/plain":
			text += string(data)
		case inline && typ == "text/html":
			body += string(data)
		default:
			_, params, _ := header.ContentDisposition()
			meta = append(meta, object{"index": len(parts), "contentType": typ, "filename": params["filename"], "size": len(data)})
			parts = append(parts, Part{typ, data})
		}
	}
	if text == "" {
		text = plain(body)
	}
	fields := object{"from": sender, "to": addresses(h, "To"), "cc": addresses(h, "Cc"), "bcc": []Address{}, "replyTo": addresses(h, "Reply-To"), "subject": subject, "text": text, "html": body, "messageId": mid, "references": refs, "inReplyTo": h.Get("In-Reply-To"), "attachments": meta, "size": len(raw)}
	if partial {
		fields["error"] = "partial_mime"
		fields["suppressWake"] = unreliableBody || strings.TrimSpace(text) == ""
	}
	return fields, parts, nil
}
