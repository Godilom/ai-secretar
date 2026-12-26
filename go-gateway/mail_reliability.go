package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"os"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxAttachmentsPerMessage = 10
	maxAttachmentBytes       = 2 << 20 // 2 MiB per stored attachment
	maxTotalAttachmentBytes  = 5 << 20 // 5 MiB total stored attachment bytes per message
	maxMIMEMessageBytes      = 6 << 20 // 6 MiB bounded MIME parse limit
	maxMIMEDepth             = 8
)

var blockedAttachmentExts = map[string]bool{
	".exe": true, ".bat": true, ".cmd": true, ".com": true, ".msi": true,
	".ps1": true, ".vbs": true, ".vbe": true, ".js": true, ".jse": true,
	".scr": true, ".pif": true, ".sh": true, ".bash": true, ".dll": true,
	".hta": true, ".jar": true, ".cpl": true, ".reg": true, ".lnk": true,
	".html": true, ".htm": true, ".svg": true, ".url": true, ".desktop": true, ".py": true, ".pl": true, ".php": true, ".iso": true, ".scf": true, ".chm": true, ".xhtml": true, ".wsf": true, ".wsh": true, ".apk": true, ".dmg": true, ".app": true,
}

var blockedAttachmentMIMEs = map[string]bool{
	"application/x-msdownload":    true,
	"application/x-msdos-program": true,
	"application/x-dosexec":       true,
	"application/x-executable":    true,
	"application/x-sh":            true,
	"application/x-shellscript":   true,
	"application/javascript":      true,
	"text/javascript":             true,
	"application/x-bat":           true,
	"application/x-msi":           true,
	"application/hta":             true,
	"application/java-archive":    true,
}

type messageAttachment struct {
	ID            int64  `json:"id"`
	Filename      string `json:"filename"`
	ContentType   string `json:"content_type"`
	SizeBytes     int64  `json:"size_bytes"`
	SHA256        string `json:"sha256,omitempty"`
	Disposition   string `json:"disposition"`
	BlockedReason string `json:"blocked_reason,omitempty"`
	Downloadable  bool   `json:"downloadable"`
}

type extractedAttachment struct {
	Filename      string
	ContentType   string
	SizeBytes     int64
	SHA256        string
	Disposition   string
	BlockedReason string
	Content       []byte
}

// mailAuthResults summarizes SPF/DKIM/DMARC tokens extracted from Authentication-Results
// headers with configured names. A matching name never proves provenance.
// CryptographicallyVerified is always false because Core does not perform local DNS/DKIM crypto verification.
type mailAuthResults struct {
	Trusted                   bool   `json:"trusted"`
	Source                    string `json:"source"` // "unverified_header", "none"
	AuthServID                string `json:"authserv_id,omitempty"`
	SPF                       string `json:"spf,omitempty"`
	DKIM                      string `json:"dkim,omitempty"`
	DMARC                     string `json:"dmarc,omitempty"`
	CryptographicallyVerified bool   `json:"cryptographically_verified"`
	Warning                   string `json:"warning,omitempty"`
}

type SentCheckOutcome struct {
	Supported  bool   `json:"supported"`
	Found      bool   `json:"found"`
	Folder     string `json:"folder,omitempty"`
	MatchedUID uint32 `json:"matched_uid,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type SentFolderChecker interface {
	CheckSentMessage(ctx context.Context, account mailAccount, password, sentMessageID, to, subject string, since time.Time) (SentCheckOutcome, error)
}

var reservedName = regexp.MustCompile(`^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])$`)

func sanitizeAttachmentFilename(raw string, index int) string {
	decoded := decodeHeader(strings.TrimSpace(raw))
	// Strip any path components from both Unix and Windows paths.
	decoded = strings.ReplaceAll(decoded, "\\", "/")
	decoded = path.Base(decoded)
	var b strings.Builder
	for _, r := range decoded {
		if r == 0 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`:*?<>|`, r) || r == '/' || r == '\\' || r == '"' || r == '\'' {
			continue
		}
		b.WriteRune(r)
	}
	name := strings.TrimSpace(b.String())
	name = strings.Trim(name, ". ")
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	if reservedName.MatchString(strings.TrimSpace(stem)) {
		name = "_" + name
	}
	if name == "" {
		name = fmt.Sprintf("attachment-%d", index)
	}
	if utf8.RuneCountInString(name) > 120 {
		runes := []rune(name)
		ext := strings.ToLower(path.Ext(name))
		if len(ext) > 0 && len(ext) <= 12 {
			name = string(runes[:120-len(ext)]) + ext
		} else {
			name = string(runes[:120])
		}
	}
	for len(name) > 220 {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		head := strings.TrimSuffix(name, ext)
		_, size := utf8.DecodeLastRuneInString(head)
		name = head[:len(head)-size] + ext
	}
	return name
}

func attachmentBlockedReason(filename, contentType string) string {
	ext := strings.ToLower(path.Ext(filename))
	for _, suffix := range strings.Split(strings.ToLower(filename), ".")[1:] {
		if blockedAttachmentExts["."+strings.TrimSpace(suffix)] {
			return "blocked_file_type"
		}
	}
	if blockedAttachmentExts[ext] {
		return "blocked_file_type"
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if blockedAttachmentMIMEs[ct] {
		return "blocked_mime_type"
	}
	return ""
}

func inspectAttachment(name, ct string, data []byte) string {
	if reason := attachmentBlockedReason(name, ct); reason != "" {
		return reason
	}
	if len(data) == 0 {
		return "empty_attachment"
	}
	if len(data) > maxAttachmentBytes {
		return "size_limit_exceeded"
	}
	if bytes.HasPrefix(data, []byte("MZ")) || bytes.HasPrefix(data, []byte("\x7fELF")) || bytes.HasPrefix(data, []byte("#!")) {
		return "blocked_content"
	}
	detected := strings.Split(http.DetectContentType(data), ";")[0]
	if detected == "text/html" || detected == "application/x-msdownload" || detected == "application/x-executable" {
		return "blocked_content"
	}
	if ct == "application/pdf" || strings.EqualFold(path.Ext(name), ".pdf") {
		if detected != "application/pdf" || ct != "application/pdf" {
			return "mime_mismatch"
		}
	}
	if strings.HasPrefix(ct, "image/") && detected != ct {
		return "mime_mismatch"
	}
	return ""
}

// extractAttachmentsAndText safely parses bounded MIME parts, extracting readable plain text
// and sanitized attachment metadata/payloads within strict count, per-file, and total byte limits.
func extractAttachmentsAndText(raw []byte) (string, []extractedAttachment) {
	if len(raw) == 0 {
		return "", nil
	}
	truncated := len(raw) > maxMIMEMessageBytes
	if truncated {
		raw = raw[:maxMIMEMessageBytes]
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return extractPlainText(raw), nil
	}
	var plainBuf, htmlBuf strings.Builder
	var atts []extractedAttachment
	var totalStored int64
	parts := 0
	incomplete := truncated

	var walk func(ctHeader, cdHeader, cteHeader string, body io.Reader, depth int)
	walk = func(ctHeader, cdHeader, cteHeader string, body io.Reader, depth int) {
		parts++
		if depth > maxMIMEDepth || parts > 128 {
			incomplete = true
			return
		}
		mediaType, params, err := mime.ParseMediaType(ctHeader)
		if err != nil {
			mediaType = "text/plain"
			params = map[string]string{}
		}
		mediaType = strings.ToLower(strings.TrimSpace(mediaType))
		if strings.HasPrefix(mediaType, "multipart/") {
			boundary := params["boundary"]
			if boundary == "" {
				incomplete = true
				return
			}
			mr := multipart.NewReader(io.LimitReader(body, maxMIMEMessageBytes), boundary)
			for i := 0; i < 64; i++ {
				part, perr := mr.NextPart()
				if perr != nil {
					if perr != io.EOF {
						incomplete = true
					}
					break
				}
				walk(
					part.Header.Get("Content-Type"),
					part.Header.Get("Content-Disposition"),
					part.Header.Get("Content-Transfer-Encoding"),
					part,
					depth+1,
				)
				_ = part.Close()
				if i == 63 {
					incomplete = true
				}
			}
			return
		}

		disp, dispParams, _ := mime.ParseMediaType(cdHeader)
		disp = strings.ToLower(strings.TrimSpace(disp))
		filename := dispParams["filename"]
		if filename == "" {
			filename = params["name"]
		}
		isAttachment := disp == "attachment" || filename != "" ||
			(!strings.HasPrefix(mediaType, "text/") && mediaType != "")

		reader := decodeTransferEncoding(body, cteHeader)
		if !isAttachment && (mediaType == "text/plain" || mediaType == "text/html") {
			data, readErr := io.ReadAll(io.LimitReader(reader, 256<<10))
			if readErr != nil {
				incomplete = true
				return
			}
			if mediaType == "text/plain" {
				if plainBuf.Len() > 0 {
					plainBuf.WriteByte('\n')
				}
				plainBuf.Write(data)
			} else if htmlBuf.Len() == 0 {
				htmlBuf.WriteString(stripHTML(string(data)))
			}
			return
		}

		if len(atts) >= maxAttachmentsPerMessage {
			return
		}
		if disp == "" {
			disp = "attachment"
		}
		safeName := sanitizeAttachmentFilename(filename, len(atts)+1)
		// Read up to maxAttachmentBytes+1 so we accurately detect oversize without OOM.
		limited, readErr := io.ReadAll(io.LimitReader(reader, maxAttachmentBytes+1))
		size := int64(len(limited))
		blocked := inspectAttachment(safeName, mediaType, limited)
		if readErr != nil {
			blocked = "invalid_encoding"
		}
		switch strings.ToLower(strings.TrimSpace(cteHeader)) {
		case "", "base64", "quoted-printable", "7bit", "8bit", "binary":
		default:
			blocked = "invalid_encoding"
		}
		if blocked == "" && size > maxAttachmentBytes {
			blocked = "size_limit_exceeded"
		}
		if blocked == "" && totalStored+size > maxTotalAttachmentBytes {
			blocked = "message_attachment_quota_exceeded"
		}
		ea := extractedAttachment{
			Filename:      safeName,
			ContentType:   mediaType,
			SizeBytes:     size,
			Disposition:   disp,
			BlockedReason: blocked,
		}
		if blocked == "" && size > 0 {
			sum := sha256.Sum256(limited)
			ea.SHA256 = hex.EncodeToString(sum[:])
			ea.Content = limited
			totalStored += size
		}
		atts = append(atts, ea)
	}

	walk(
		msg.Header.Get("Content-Type"),
		msg.Header.Get("Content-Disposition"),
		msg.Header.Get("Content-Transfer-Encoding"),
		msg.Body,
		0,
	)

	if incomplete {
		for i := range atts {
			if atts[i].BlockedReason == "" {
				atts[i].BlockedReason = "incomplete_mime"
			}
			atts[i].Content = nil
			atts[i].SHA256 = ""
		}
	}
	text := strings.TrimSpace(plainBuf.String())
	if text == "" {
		text = strings.TrimSpace(htmlBuf.String())
	}

	return text, atts
}

func decodeTransferEncoding(r io.Reader, cte string) io.Reader {
	switch strings.ToLower(strings.TrimSpace(cte)) {
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	default:
		return r
	}
}

var (
	authTokenRe = regexp.MustCompile(`(?i)\b(spf|dkim|dmarc)=([a-z0-9_-]+)`)
	validAuthV  = map[string]bool{
		"pass": true, "fail": true, "softfail": true, "neutral": true,
		"none": true, "permerror": true, "temperror": true, "policy": true,
		"bestguesspass": true,
	}
)

func parseTrustedHostsList(accountHosts string) []string {
	raw := accountHosts
	if env := strings.TrimSpace(os.Getenv("TRUSTED_AUTH_HOSTS")); env != "" {
		if raw != "" {
			raw += ","
		}
		raw += env
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		h := strings.ToLower(strings.TrimSpace(part))
		h = strings.TrimPrefix(h, ".")
		if h == "" || len(h) > 253 || strings.ContainsAny(h, " \t\r\n;:/") || seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

func hostMatchesTrusted(authServID string, trusted []string) bool {
	id := strings.ToLower(strings.TrimSpace(authServID))
	id = strings.Trim(id, ".;")
	if id == "" {
		return false
	}
	for _, t := range trusted {
		if id == t || strings.HasSuffix(id, "."+t) {
			return true
		}
	}
	return false
}

// parseTrustedAuthResults inspects Authentication-Results headers strictly against
// configured trusted authserv-id hosts. Untrusted or absent headers are explicitly
// marked unverified and never misrepresented as cryptographic verification.
func parseTrustedAuthResults(headers []string, accountTrustedHosts string) mailAuthResults {
	if len(headers) == 0 {
		return mailAuthResults{
			Trusted:                   false,
			Source:                    "none",
			CryptographicallyVerified: false,
		}
	}
	if len(headers) > 1 {
		return mailAuthResults{Source: "unverified_header", Warning: "Несколько заголовков Authentication-Results. Происхождение не подтверждено."}
	}
	trustedHosts := parseTrustedHostsList(accountTrustedHosts)
	if len(trustedHosts) > 0 {
		for _, raw := range headers {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			semi := strings.IndexByte(trimmed, ';')
			if semi <= 0 {
				continue
			}
			authServ := strings.TrimSpace(trimmed[:semi])
			if sp := strings.IndexAny(authServ, " \t"); sp > 0 {
				authServ = authServ[:sp]
			}
			if !hostMatchesTrusted(authServ, trustedHosts) {
				continue
			}
			res := mailAuthResults{
				Trusted:                   false,
				Source:                    "unverified_header",
				AuthServID:                strings.ToLower(authServ),
				CryptographicallyVerified: false,
			}
			rest := trimmed[semi+1:]
			for _, m := range authTokenRe.FindAllStringSubmatch(rest, -1) {
				k := strings.ToLower(m[1])
				v := strings.ToLower(m[2])
				if !validAuthV[v] {
					continue
				}
				switch k {
				case "spf":
					if res.SPF == "" {
						res.SPF = v
					}
				case "dkim":
					if res.DKIM == "" {
						res.DKIM = v
					}
				case "dmarc":
					if res.DMARC == "" {
						res.DMARC = v
					}
				}
			}
			if res.DMARC == "fail" || (res.SPF == "fail" && res.DKIM == "fail") {
				res.Warning = "неподтверждённый заголовок сообщает о провале проверки подлинности отправителя (SPF/DKIM/DMARC)"
			}
			return res
		}
	}
	return mailAuthResults{
		Trusted:                   false,
		Source:                    "unverified_header",
		CryptographicallyVerified: false,
	}
}

func generateOutgoingMessageID() string {
	buf := make([]byte, 16)
	rand.Read(buf)
	return fmt.Sprintf("<aisec.%s@local.invalid>", hex.EncodeToString(buf))
}

func (s mailStore) listAttachments(ctx context.Context, messageID int64) ([]messageAttachment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, filename, content_type, size_bytes, sha256, disposition, blocked_reason,
		(blocked_reason = '' AND content IS NOT NULL AND length(content) > 0)
		FROM message_attachments
		WHERE owner_id=? AND message_id=?
		ORDER BY id ASC`, s.ownerID, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []messageAttachment{}
	for rows.Next() {
		var a messageAttachment
		var downloadable int
		if err = rows.Scan(&a.ID, &a.Filename, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.Disposition, &a.BlockedReason, &downloadable); err != nil {
			return nil, err
		}
		a.Downloadable = downloadable != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// GET /api/emails/{id}/attachments/{att_id}
func handleDownloadAttachment(w http.ResponseWriter, r *http.Request, store mailStore, message scopedMessage) {
	attID, ok := parseID(w, r.PathValue("att_id"))
	if !ok {
		return
	}
	var filename, contentType, blockedReason, digest string
	var content []byte
	err := store.db.QueryRowContext(r.Context(), `SELECT filename, content_type, blocked_reason, content,sha256
		FROM message_attachments
		WHERE owner_id=? AND message_id=? AND id=? AND EXISTS (
			SELECT 1 FROM messages WHERE owner_id=message_attachments.owner_id AND id=message_attachments.message_id AND deleted_at IS NULL
		)`, store.ownerID, message.ID, attID).
		Scan(&filename, &contentType, &blockedReason, &content, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "вложение не найдено")
		return
	}
	if err != nil {
		writeActionError(w, err)
		return
	}
	if blockedReason == "" {
		filename = sanitizeAttachmentFilename(filename, 1)
		blockedReason = inspectAttachment(filename, contentType, content)
		sum := sha256.Sum256(content)
		if digest != hex.EncodeToString(sum[:]) {
			blockedReason = "integrity_error"
		}
	}
	if blockedReason != "" || len(content) == 0 {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "скачивание вложения заблокировано политикой безопасности",
			"code":  blockedReason,
		})
		return
	}
	// Always force download with sandbox CSP and octet-stream so browsers never execute attachment bytes.
	safeDisp := mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	if safeDisp == "" {
		safeDisp = `attachment; filename="attachment.bin"`
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", safeDisp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

func parseAuthResultsJSON(raw string) *mailAuthResults {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	var res mailAuthResults
	if json.Unmarshal([]byte(trimmed), &res) != nil {
		return nil
	}
	// Rows written by older builds may have treated a matching name as proof.
	res.Trusted = false
	res.CryptographicallyVerified = false
	if res.Source != "none" {
		res.Source = "unverified_header"
	}
	return &res
}

func normalizeSyncMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "unseen_only" {
		mode = "unseen"
	}
	if mode == "" {
		return "all", nil
	}
	if mode != "all" && mode != "unseen" {
		return "", fmt.Errorf("%w: sync_mode должен быть all или unseen", errInvalidAccount)
	}
	return mode, nil
}

func normalizeBackfillDays(days int) (int, error) {
	if days < 1 || days > 365 {
		return 0, fmt.Errorf("%w: initial_backfill_days должен быть от 1 до 365", errInvalidAccount)
	}
	return days, nil
}

func normalizeTrustedAuthHosts(raw string) (string, error) {
	if utf8.RuneCountInString(raw) > 512 || strings.ContainsAny(raw, "\r\n\x00;") {
		return "", fmt.Errorf("%w: некорректный список trusted_auth_hosts", errInvalidAccount)
	}
	var cleaned []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		h := strings.ToLower(strings.TrimSpace(part))
		if h == "" {
			continue
		}
		if len(h) > 253 || strings.ContainsAny(h, " \t:/\\") {
			return "", fmt.Errorf("%w: некорректный домен в trusted_auth_hosts", errInvalidAccount)
		}
		if !seen[h] {
			seen[h] = true
			cleaned = append(cleaned, h)
		}
	}
	return strings.Join(cleaned, ","), nil
}
