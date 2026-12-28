// Package images validates case image evidence before it enters model context or the reviewer UI.
package images

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	MaxImages     = 8
	MaxDecoded    = 256 << 10
	MaxDataURL    = 400 << 10
	MaxCaption    = 500
	MaxHTTPSURL   = 2048
	pngMagic      = "\x89PNG\r\n\x1a\n"
	jpegMagic     = "\xff\xd8\xff"
	gifMagicGIF87 = "GIF87a"
	gifMagicGIF89 = "GIF89a"
)

var allowedMIME = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpeg",
	"image/jpg":  "jpeg",
	"image/webp": "webp",
	"image/gif":  "gif",
}

// Normalize validates and copies image attachments. Empty input stays empty.
func Normalize(caseID string, in []model.ImageEvidence) ([]model.ImageEvidence, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxImages {
		return nil, fmt.Errorf("at most %d images may be attached", MaxImages)
	}
	out := make([]model.ImageEvidence, 0, len(in))
	seen := map[string]bool{}
	for i, raw := range in {
		img, err := Validate(raw)
		if err != nil {
			return nil, fmt.Errorf("image %d: %w", i, err)
		}
		if img.ID == "" {
			img.ID = ids.New("img")
		}
		if seen[img.ID] {
			return nil, fmt.Errorf("duplicate image id %s", img.ID)
		}
		seen[img.ID] = true
		img.CaseID = caseID
		out = append(out, img)
	}
	return out, nil
}

// Validate checks one image URL or data URL against the MIME, size, and SSRF allowlists.
func Validate(in model.ImageEvidence) (model.ImageEvidence, error) {
	img := in
	img.URL = strings.TrimSpace(img.URL)
	img.MIME = strings.ToLower(strings.TrimSpace(img.MIME))
	img.Alt = clip(img.Alt)
	img.Caption = clip(img.Caption)
	img.Name = strings.TrimSpace(img.Name)
	img.Source = strings.TrimSpace(img.Source)
	if img.URL == "" {
		return img, fmt.Errorf("image url is required")
	}
	lower := strings.ToLower(img.URL)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "file:") || strings.HasPrefix(lower, "vbscript:") {
		return img, fmt.Errorf("image url scheme is not allowed")
	}
	if strings.Contains(lower, "<script") || strings.Contains(lower, "image/svg") {
		return img, fmt.Errorf("svg and script image payloads are refused")
	}
	switch {
	case strings.HasPrefix(lower, "data:"):
		return validateDataURL(img)
	case strings.HasPrefix(lower, "https://"):
		return validateHTTPS(img)
	default:
		return img, fmt.Errorf("images must use https:// or data:image/(png|jpeg|webp|gif);base64,")
	}
}

func validateDataURL(img model.ImageEvidence) (model.ImageEvidence, error) {
	if len(img.URL) > MaxDataURL {
		return img, fmt.Errorf("data url exceeds %d bytes", MaxDataURL)
	}
	const marker = ";base64,"
	idx := strings.Index(strings.ToLower(img.URL), marker)
	if idx < 0 || !strings.HasPrefix(strings.ToLower(img.URL), "data:image/") {
		return img, fmt.Errorf("data urls must be data:image/(png|jpeg|webp|gif);base64,")
	}
	mime := strings.ToLower(img.URL[len("data:"):idx])
	kind, ok := allowedMIME[mime]
	if !ok {
		return img, fmt.Errorf("image mime %s is not allowed", mime)
	}
	payload := img.URL[idx+len(marker):]
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(payload)
		if err != nil {
			return img, fmt.Errorf("image data is not valid base64")
		}
	}
	if len(decoded) == 0 {
		return img, fmt.Errorf("image data is empty")
	}
	if len(decoded) > MaxDecoded {
		return img, fmt.Errorf("image exceeds %d decoded bytes", MaxDecoded)
	}
	if err := matchMagic(kind, decoded); err != nil {
		return img, err
	}
	if mime == "image/jpg" {
		mime = "image/jpeg"
	}
	img.MIME = mime
	img.ByteSize = len(decoded)
	if img.Source == "" {
		img.Source = "inline"
	}
	return img, nil
}

func validateHTTPS(img model.ImageEvidence) (model.ImageEvidence, error) {
	if len(img.URL) > MaxHTTPSURL {
		return img, fmt.Errorf("https image url is too long")
	}
	parsed, err := url.Parse(img.URL)
	if err != nil {
		return img, fmt.Errorf("image url is invalid")
	}
	if parsed.Scheme != "https" {
		return img, fmt.Errorf("image urls must use https")
	}
	if parsed.User != nil {
		return img, fmt.Errorf("image urls must not include credentials")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return img, fmt.Errorf("image url host is required")
	}
	if blockedHost(host) {
		return img, fmt.Errorf("image url host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && blockedIP(ip) {
		return img, fmt.Errorf("image url must not target a private or local address")
	}
	if img.MIME != "" {
		if _, ok := allowedMIME[img.MIME]; !ok {
			return img, fmt.Errorf("image mime %s is not allowed", img.MIME)
		}
		if img.MIME == "image/jpg" {
			img.MIME = "image/jpeg"
		}
	}
	if img.Source == "" {
		img.Source = host
	}
	return img, nil
}

func matchMagic(kind string, decoded []byte) error {
	switch kind {
	case "png":
		if !strings.HasPrefix(string(decoded), pngMagic) {
			return fmt.Errorf("png magic bytes do not match")
		}
	case "jpeg":
		if len(decoded) < 3 || string(decoded[:3]) != jpegMagic {
			return fmt.Errorf("jpeg magic bytes do not match")
		}
	case "gif":
		if !strings.HasPrefix(string(decoded), gifMagicGIF87) && !strings.HasPrefix(string(decoded), gifMagicGIF89) {
			return fmt.Errorf("gif magic bytes do not match")
		}
	case "webp":
		if len(decoded) < 12 || string(decoded[:4]) != "RIFF" || string(decoded[8:12]) != "WEBP" {
			return fmt.Errorf("webp magic bytes do not match")
		}
	}
	return nil
}

func blockedHost(host string) bool {
	switch host {
	case "localhost", "localhost.localdomain", "metadata.google.internal", "metadata", "0.0.0.0":
		return true
	}
	return strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal")
}

func blockedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= MaxCaption {
		return s
	}
	runes := []rune(s)
	return string(runes[:MaxCaption])
}

// SafeRenderURL reports whether the UI may place the URL in an img src.
func SafeRenderURL(raw string) bool {
	_, err := Validate(model.ImageEvidence{URL: raw})
	return err == nil
}

// ProviderURL returns the value passed to a multimodal image_url part.
func ProviderURL(img model.ImageEvidence) string {
	return img.URL
}
