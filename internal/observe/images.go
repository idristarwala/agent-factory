package observe

import (
	"database/sql"
	"strings"

	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// prepareImages validates incoming images and fetches the remote ones. It stores
// nothing.
func (s *Service) prepareImages(caseID string, incoming []model.ImageEvidence) ([]model.ImageEvidence, error) {
	normalized, err := images.Normalize(caseID, incoming)
	if err != nil {
		return nil, s.Host.Refuse("Admit", err.Error())
	}
	for i, img := range normalized {
		if strings.HasPrefix(strings.ToLower(img.URL), "https://") {
			snap, snapErr := images.Snapshot(img, s.Host.EgressPolicy())
			if snapErr != nil {
				return nil, s.Host.Refuse("Admit", snapErr.Error())
			}
			normalized[i] = snap
		}
	}
	return normalized, nil
}

func (s *Service) storeImagesTx(tx *sql.Tx, list []model.ImageEvidence, now string) error {
	for _, img := range list {
		if err := s.Host.Store().PutCaseImageTx(tx, img, "", now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) caseImages(c model.Case) []model.ImageEvidence {
	if len(c.Images) > 0 {
		return c.Images
	}
	stored, err := s.Host.Store().ListCaseImages(c.ID)
	if err != nil {
		return nil
	}
	return stored
}

func providerImages(list []model.ImageEvidence) []providers.ImagePart {
	out := make([]providers.ImagePart, 0, len(list))
	for _, img := range list {
		if !images.SafeRenderURL(img.URL) {
			continue
		}
		out = append(out, providers.ImagePart{
			URL: img.URL, MIME: img.MIME, Alt: first(first(img.Alt, img.Caption), first(img.Name, img.ID)),
		})
	}
	return out
}

func imageIDs(list []model.ImageEvidence) []string {
	out := make([]string, 0, len(list))
	for _, img := range list {
		if img.ID != "" {
			out = append(out, img.ID)
		}
	}
	return out
}

func (s *Service) decisionForProposal(proposalID string) (model.Decision, error) {
	all, err := s.Host.Store().Find("decision", "proposal_id", proposalID)
	if err != nil {
		return model.Decision{}, err
	}
	if len(all) == 0 {
		return model.Decision{}, s.Host.Refuse("pipeline", "decision is required")
	}
	return decode[model.Decision](all[len(all)-1])
}

func (s *Service) AttachCaseImages(caseID string, incoming []model.ImageEvidence) (model.Case, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return c, err
	}
	if len(incoming) == 0 {
		return c, nil
	}
	prepared, err := s.prepareImages(c.ID, incoming)
	if err != nil {
		return c, err
	}
	c.Images = append(append([]model.ImageEvidence{}, c.Images...), prepared...)
	c.UpdatedAt = s.Host.Clock().NowISO()
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		if err := s.storeImagesTx(tx, prepared, c.UpdatedAt); err != nil {
			return err
		}
		return s.Host.Store().PutTx(tx, "case", c.ID, c)
	})
	if err != nil {
		return c, err
	}
	return s.Host.GetCase(caseID)
}
