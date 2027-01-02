package forecast

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TSFMRequest is a foundation-model forecast request.
type TSFMRequest struct {
	History    []float64            `json:"history"`
	Horizon    int                  `json:"horizon"`
	Covariates map[string][]float64 `json:"covariates,omitempty"`
	Model      string               `json:"model"`
	Quantiles  []float64            `json:"quantiles,omitempty"`
}

// TSFMConfigured reports whether this process can reach a foundation model.
func TSFMConfigured() bool {
	return strings.TrimSpace(os.Getenv("AGENT_FACTORY_TSFM_HTTP_URL")) != ""
}

// ForecastTSFM calls a local weights directory or HTTP adapter. Missing weights
// fail explicitly. The Go fallback is never substituted for a TSFM.
func ForecastTSFM(req TSFMRequest) (Forecast, error) {
	started := time.Now()
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(os.Getenv("AGENT_FACTORY_TSFM_MODEL"))
	}
	if model == "" {
		model = "chronos-bolt"
	}
	if url := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TSFM_HTTP_URL")); url != "" {
		fc, err := callTSFMHTTP(url, req, model)
		if err != nil {
			return Forecast{}, err
		}
		fc.Fallback = false
		if fc.Engine == "" {
			fc.Engine = EngineHTTPAdapter
		}
		_ = started
		return fc, nil
	}
	dir := strings.TrimSpace(os.Getenv("AGENT_FACTORY_TSFM_MODEL_DIR"))
	if dir == "" {
		return Forecast{}, fmt.Errorf("tsfm weights missing: set AGENT_FACTORY_TSFM_MODEL_DIR or AGENT_FACTORY_TSFM_HTTP_URL")
	}
	if !weightsPresent(dir) {
		return Forecast{}, fmt.Errorf("tsfm weights missing in %s", dir)
	}
	return Forecast{}, fmt.Errorf("local tsfm runtime is provided by the Python sidecar; weights found in %s but Go core will not silently substitute a fallback", dir)
}

func weightsPresent(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if strings.HasSuffix(name, ".safetensors") || strings.HasSuffix(name, ".bin") || strings.HasSuffix(name, ".pt") || name == "config.json" {
			return true
		}
		if e.IsDir() {
			if weightsPresent(filepath.Join(dir, e.Name())) {
				return true
			}
		}
	}
	return false
}

func callTSFMHTTP(url string, req TSFMRequest, model string) (Forecast, error) {
	body, _ := json.Marshal(map[string]any{
		"history": req.History, "horizon": req.Horizon, "covariates": req.Covariates,
		"model": model, "quantiles": req.Quantiles,
	})
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return Forecast{}, fmt.Errorf("tsfm http adapter: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return Forecast{}, fmt.Errorf("tsfm http adapter status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var fc Forecast
	if err := json.Unmarshal(raw, &fc); err != nil {
		return Forecast{}, fmt.Errorf("tsfm http adapter decode: %w", err)
	}
	if len(fc.Point) == 0 {
		return Forecast{}, fmt.Errorf("tsfm http adapter returned no point forecast")
	}
	if fc.Model == "" {
		fc.Model = model
	}
	return fc, nil
}
