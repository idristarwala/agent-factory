package secrets

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
)

func kmsWrap(keyID string, dek []byte) ([]byte, error) {
	noteKMSCall()
	return kmsCall("TrentService.Encrypt", map[string]any{
		"KeyId":     keyID,
		"Plaintext": base64.StdEncoding.EncodeToString(dek),
	}, "CiphertextBlob")
}

func kmsUnwrap(wrapped []byte) ([]byte, error) {
	noteKMSCall()
	raw, err := kmsCall("TrentService.Decrypt", map[string]any{
		"CiphertextBlob": base64.StdEncoding.EncodeToString(wrapped),
	}, "Plaintext")
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func kmsCall(target string, payload map[string]any, field string) ([]byte, error) {
	region := strings.TrimSpace(os.Getenv("AGENT_FACTORY_KMS_REGION"))
	if region == "" {
		region = strings.TrimSpace(os.Getenv("AWS_REGION"))
	}
	if region == "" {
		region = "us-east-1"
	}
	endpoint := strings.TrimSpace(os.Getenv("AGENT_FACTORY_KMS_ENDPOINT"))
	if endpoint == "" {
		endpoint = "https://kms." + region + ".amazonaws.com"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", target)
	if err := signAWS(req, body, region, "kms"); err != nil {
		return nil, err
	}
	resp, err := kmsHTTPClient(endpoint).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("kms HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	encoded, _ := parsed[field].(string)
	if encoded == "" {
		return nil, fmt.Errorf("kms response missing %s", field)
	}
	return base64.StdEncoding.DecodeString(encoded)
}

func kmsHTTPClient(endpoint string) *http.Client {
	policy := egress.FromEnv()
	if parsed, err := url.Parse(endpoint); err == nil {
		host := parsed.Hostname()
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() || strings.EqualFold(host, "localhost") {
			policy = egress.LoopbackForTest()
		}
	}
	return policy.Client(10 * time.Second)
}

func signAWS(req *http.Request, body []byte, region, service string) error {
	access := strings.TrimSpace(os.Getenv("AWS_ACCESS_KEY_ID"))
	secret := strings.TrimSpace(os.Getenv("AWS_SECRET_ACCESS_KEY"))
	if access == "" || secret == "" {
		return fmt.Errorf("KMS wrap requires AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
	}
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	payloadHash := sha256Hex(body)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	token := strings.TrimSpace(os.Getenv("AWS_SESSION_TOKEN"))
	if token != "" {
		req.Header.Set("X-Amz-Security-Token", token)
	}
	canonicalHeaders := "content-type:" + req.Header.Get("Content-Type") + "\n" +
		"host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "content-type;host;x-amz-content-sha256;x-amz-date"
	if token != "" {
		canonicalHeaders += "x-amz-security-token:" + token + "\n"
		signedHeaders += ";x-amz-security-token"
	}
	canonicalHeaders += "x-amz-target:" + req.Header.Get("X-Amz-Target") + "\n"
	signedHeaders += ";x-amz-target"
	canonical := strings.Join([]string{req.Method, "/", "", canonicalHeaders, signedHeaders, payloadHash}, "\n")
	scope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, sha256Hex([]byte(canonical))}, "\n")
	signingKey := aws4Key(secret, dateStamp, region, service)
	sig := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+access+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+sig)
	return nil
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func aws4Key(secret, date, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), []byte(date))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	return hmacSHA256(kService, []byte("aws4_request"))
}

// SignAWSForTest exposes SigV4 signing for unit tests.
func SignAWSForTest(req *http.Request, body []byte, region, service string) error {
	return signAWS(req, body, region, service)
}
