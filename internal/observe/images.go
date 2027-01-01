package observe

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (s *Service) attachImages(c *model.Case, incoming []model.ImageEvidence) error {
	if len(incoming) == 0 {
		return nil
	}
	normalized, err := images.Normalize(c.ID, incoming)
	if err != nil {
		return s.Host.Refuse("Admit", err.Error())
	}
	for i, img := range normalized {
		if strings.HasPrefix(strings.ToLower(img.URL), "https://") {
			snap, snapErr := images.Snapshot(img, s.Host.EgressPolicy())
			if snapErr != nil {
				return s.Host.Refuse("Admit", snapErr.Error())
			}
			normalized[i] = snap
		}
	}
	c.Images = append([]model.ImageEvidence{}, c.Images...)
	c.Images = append(c.Images, normalized...)
	now := s.Host.Clock().NowISO()
	for _, img := range normalized {
		if err := s.Host.Store().PutCaseImage(img, "", now); err != nil {
			return err
		}
	}
	c.UpdatedAt = now
	return s.Host.Save("case", c.ID, *c)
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
	if err := s.attachImages(&c, incoming); err != nil {
		return c, err
	}
	return s.Host.GetCase(caseID)
}
