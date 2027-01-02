package store

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/egress"
)

const defaultS3UploadTimeout = 60 * time.Second

func putS3Object(policy RetentionPolicy, key string, payload []byte) error {
	endpoint := policy.S3Endpoint
	if endpoint == "" {
		endpoint = "https://" + policy.S3Bucket + ".s3." + policy.S3Region + ".amazonaws.com"
	}
	rawURL := strings.TrimRight(endpoint, "/") + "/" + strings.TrimLeft(key, "/")
	if !strings.Contains(endpoint, policy.S3Bucket) && policy.S3Endpoint != "" {
		rawURL = strings.TrimRight(endpoint, "/") + "/" + policy.S3Bucket + "/" + strings.TrimLeft(key, "/")
	}
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	egressPolicy := egress.FromEnv()
	if policy.S3EgressPolicy != nil {
		egressPolicy = *policy.S3EgressPolicy
	}
	if err := egressPolicy.ValidateURL(parsedURL); err != nil {
		return fmt.Errorf("s3 egress refused: %w", err)
	}
	req, err := http.NewRequest(http.MethodPut, rawURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/gzip")
	if err := signS3(req, payload, policy.S3Region); err != nil {
		return err
	}
	timeout := policy.S3Timeout
	if timeout <= 0 {
		timeout = defaultS3UploadTimeout
	}
	client := egressPolicy.Client(timeout)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("s3 put HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func signS3(req *http.Request, body []byte, region string) error {
	access := strings.TrimSpace(os.Getenv("AWS_ACCESS_KEY_ID"))
	secret := strings.TrimSpace(os.Getenv("AWS_SECRET_ACCESS_KEY"))
	if access == "" || secret == "" {
		return fmt.Errorf("S3 archive requires AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY")
	}
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256HexStore(body)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	token := strings.TrimSpace(os.Getenv("AWS_SESSION_TOKEN"))
	if token != "" {
		req.Header.Set("X-Amz-Security-Token", token)
	}
	parsed, _ := url.Parse(req.URL.String())
	canonicalURI := parsed.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalHeaders := "host:" + req.URL.Host + "\n" + "x-amz-content-sha256:" + payloadHash + "\n" + "x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	if token != "" {
		canonicalHeaders += "x-amz-security-token:" + token + "\n"
		signedHeaders += ";x-amz-security-token"
	}
	canonical := strings.Join([]string{req.Method, canonicalURI, "", canonicalHeaders, signedHeaders, payloadHash}, "\n")
	scope := dateStamp + "/" + region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, sha256HexStore([]byte(canonical))}, "\n")
	signingKey := aws4KeyStore(secret, dateStamp, region, "s3")
	sig := hex.EncodeToString(hmacSHA256Store(signingKey, []byte(stringToSign)))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+access+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+sig)
	return nil
}

func sha256HexStore(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256Store(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func aws4KeyStore(secret, date, region, service string) []byte {
	kDate := hmacSHA256Store([]byte("AWS4"+secret), []byte(date))
	kRegion := hmacSHA256Store(kDate, []byte(region))
	kService := hmacSHA256Store(kRegion, []byte(service))
	return hmacSHA256Store(kService, []byte("aws4_request"))
}
