package api

import (
	"net/http"
	"strings"
)

// domainDetectors serves:
//   - GET  /api/domains/{id}/detectors
//   - POST /api/domains/{id}/detectors/{detectorId}/retire
//   - POST /api/domains/{id}/detectors/{detectorId}/restore
func (s *Server) domainDetectors(w http.ResponseWriter, r *http.Request, domainID string, rest []string) {
	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		active, versions, err := s.fac(r).ListDetectors(domainID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"domain_id": domainID,
			"detectors": active,
			"versions":  versions,
		})
	case len(rest) == 2 && rest[1] == "retire" && r.Method == http.MethodPost:
		var in struct {
			Reason string `json:"reason"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		detectorID := strings.TrimSpace(rest[0])
		err := s.fac(r).RetireDetector(actor(r).ID, domainID, detectorID, in.Reason)
		writeResult(w, map[string]any{"domain_id": domainID, "detector_id": detectorID, "status": "retired"}, err)
	case len(rest) == 2 && rest[1] == "restore" && r.Method == http.MethodPost:
		var in struct {
			Version int `json:"version"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		detectorID := strings.TrimSpace(rest[0])
		restored, err := s.fac(r).RestoreDetectorVersion(actor(r).ID, domainID, detectorID, in.Version)
		writeResult(w, restored, err)
	default:
		writeMethod(w, "GET /api/domains/{id}/detectors, POST /api/domains/{id}/detectors/{detectorId}/retire, POST /api/domains/{id}/detectors/{detectorId}/restore")
	}
}
