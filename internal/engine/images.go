package engine

import (
	"strings"

	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (f *Factory) attachImages(c *model.Case, incoming []model.ImageEvidence) error {
	if len(incoming) == 0 {
		return nil
	}
	normalized, err := images.Normalize(c.ID, incoming)
	if err != nil {
		return f.refuse("Admit", err.Error())
	}
	for i, img := range normalized {
		if strings.HasPrefix(strings.ToLower(img.URL), "https://") {
			snap, snapErr := images.Snapshot(img, f.EgressPolicy())
			if snapErr != nil {
				return f.refuse("Admit", snapErr.Error())
			}
			normalized[i] = snap
		}
	}
	c.Images = append([]model.ImageEvidence{}, c.Images...)
	c.Images = append(c.Images, normalized...)
	now := f.Clock.NowISO()
	for _, img := range normalized {
		if err := f.Store.PutCaseImage(img, "", now); err != nil {
			return err
		}
	}
	c.UpdatedAt = now
	return f.save("case", c.ID, *c)
}

func (f *Factory) caseImages(c model.Case) []model.ImageEvidence {
	if len(c.Images) > 0 {
		return c.Images
	}
	stored, err := f.Store.ListCaseImages(c.ID)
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

func (f *Factory) decisionForProposal(proposalID string) (model.Decision, error) {
	all, err := f.Store.Find("decision", "proposal_id", proposalID)
	if err != nil {
		return model.Decision{}, err
	}
	if len(all) == 0 {
		return model.Decision{}, f.refuse("pipeline", "decision is required")
	}
	return decode[model.Decision](all[len(all)-1])
}

func (f *Factory) AttachCaseImages(caseID string, incoming []model.ImageEvidence) (model.Case, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return c, err
	}
	if err := f.attachImages(&c, incoming); err != nil {
		return c, err
	}
	return f.getCase(caseID)
}
