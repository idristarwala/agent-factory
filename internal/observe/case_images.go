package observe

import (
	"context"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	imageNotOpened = "the image could not be opened"
	imageLeftOut   = "not attached: a case holds a limited number of images"
	// ImageChars is about how much text costs as many tokens as one image.
	ImageChars = 4500
	imageChars = ImageChars
)

// looksLikeImage reports whether a value is an inline image or a link to an image file.
func looksLikeImage(value string) bool {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value[:min(len(value), 11)])
	if strings.HasPrefix(lower, "data:image/") {
		return true
	}
	if !strings.HasPrefix(lower, "https://") || strings.ContainsAny(value, " \n\t") {
		return false
	}
	link, err := url.Parse(value)
	if err != nil {
		return false
	}
	switch strings.ToLower(path.Ext(link.Path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	}
	return false
}

// takeImages attaches the images a case's fields hold. A link stays readable in
// its field. An inline image is replaced by its name, so agents get the picture
// and not its bytes as text. It also gives back what the fields with an unusable
// image now say, for markFailedImages.
func takeImages(item LabeledCase) (LabeledCase, map[string]bool) {
	broken := map[string]bool{}
	attached := append([]model.ImageEvidence{}, item.Images...)
	take := func(field string, value any) any {
		return replaceImages(value, func(link string) string {
			img := model.ImageEvidence{ID: ids.New("img"), Name: field, Alt: field, URL: strings.TrimSpace(link)}
			said, inline := link, !strings.HasPrefix(strings.ToLower(img.URL), "https://")
			if inline {
				hash, _ := canonical.Hash(img.URL)
				said = "attached image " + clipRunes(hash, 12)
				if _, err := images.Validate(img); err != nil {
					said += " (" + imageNotOpened + ")"
					broken[said] = true
					return said
				}
			}
			for _, known := range attached {
				if known.URL == img.URL {
					return said
				}
			}
			if len(attached) >= images.MaxImages {
				return said + " (" + imageLeftOut + ")"
			}
			attached = append(attached, img)
			return said
		})
	}
	if item.Input != nil {
		input := make(map[string]any, len(item.Input))
		for _, field := range sortedKeys(item.Input) {
			input[field] = take(field, item.Input[field])
		}
		item.Input = input
	}
	evidence := append([]InlineEvidence{}, item.Evidence...)
	for i := range evidence {
		evidence[i].Value = take(evidence[i].Name, evidence[i].Value)
	}
	item.Evidence = markFailedImages(evidence, broken)
	if len(attached) > 0 {
		item.Images = attached
	}
	return item, broken
}

// markFailedImages says that a picture that could not be opened is failed
// evidence, not present evidence.
func markFailedImages(evidence []InlineEvidence, broken map[string]bool) []InlineEvidence {
	for i := range evidence {
		if said, ok := evidence[i].Value.(string); ok && broken[strings.TrimSpace(said)] {
			evidence[i].Status = model.EvidenceFailed
		}
	}
	return evidence
}

// replaceImages rewrites the texts in a value that hold an image.
func replaceImages(value any, change func(string) string) any {
	switch v := value.(type) {
	case string:
		if looksLikeImage(v) {
			return change(v)
		}
	case []any:
		out := make([]any, len(v))
		for i, entry := range v {
			out[i] = replaceImages(entry, change)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for _, name := range sortedKeys(v) {
			out[name] = replaceImages(v[name], change)
		}
		return out
	}
	return value
}

// pictures keeps what each image link held the first time it was opened.
type pictures struct {
	mu   sync.Mutex
	byID map[string]*picture
}

type picture struct {
	once sync.Once
	img  model.ImageEvidence
	err  error
}

type picturesKey struct{}

// withPictures makes every openImages call under this context share one set of
// pictures, so designs, rules, one agent and a team are compared on the same ones.
func withPictures(ctx context.Context) context.Context {
	if _, ok := ctx.Value(picturesKey{}).(*pictures); ok {
		return ctx
	}
	return context.WithValue(ctx, picturesKey{}, &pictures{byID: map[string]*picture{}})
}

func (p *pictures) open(ctx context.Context, img model.ImageEvidence, policy egress.Policy) (model.ImageEvidence, error) {
	img.URL = strings.TrimSpace(img.URL)
	p.mu.Lock()
	one := p.byID[img.URL]
	if one == nil {
		one = &picture{}
		p.byID[img.URL] = one
	}
	p.mu.Unlock()
	one.once.Do(func() {
		if one.err = ctx.Err(); one.err != nil {
			return
		}
		if one.img, one.err = images.Validate(img); one.err == nil {
			one.img, one.err = images.Snapshot(one.img, policy)
		}
	})
	return one.img, one.err
}

func linksOut(img model.ImageEvidence) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(img.URL)), "https://")
}

// openImages gives back copies of the cases with their linked images fetched.
// The cases passed in keep their links. A link that fails is said to have
// failed: the case still runs without that picture.
func (s *Service) openImages(ctx context.Context, cases []LabeledCase) []LabeledCase {
	links := map[string]model.ImageEvidence{}
	for _, item := range cases {
		for _, img := range item.Images {
			if linksOut(img) {
				links[img.URL] = img
			}
		}
	}
	if len(links) == 0 {
		return cases
	}
	known := withPictures(ctx).Value(picturesKey{}).(*pictures)
	policy := s.Host.EgressPolicy()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, img := range links {
		wg.Add(1)
		go func(img model.ImageEvidence) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			_, _ = known.open(ctx, img, policy)
		}(img)
	}
	wg.Wait()
	out := make([]LabeledCase, len(cases))
	for i, item := range cases {
		var kept []model.ImageEvidence
		failed := map[string]bool{}
		for _, img := range item.Images {
			if linksOut(img) {
				got, err := known.open(ctx, img, policy)
				if err != nil {
					failed[strings.TrimSpace(img.URL)] = true
					continue
				}
				img.URL, img.MIME, img.ByteSize, img.Source = got.URL, got.MIME, got.ByteSize, got.Source
			}
			kept = append(kept, img)
		}
		item.Images = kept
		if len(failed) > 0 {
			item = noteFailedImages(item, failed)
		}
		out[i] = item
	}
	return out
}

func noteFailedImages(item LabeledCase, failed map[string]bool) LabeledCase {
	note := func(value any) any {
		return replaceImages(value, func(link string) string {
			if failed[strings.TrimSpace(link)] {
				return link + " (" + imageNotOpened + ")"
			}
			return link
		})
	}
	input := make(map[string]any, len(item.Input))
	for field, value := range item.Input {
		input[field] = note(value)
	}
	item.Input = input
	evidence := markFailedImages(append([]InlineEvidence{}, item.Evidence...), failed)
	for i := range evidence {
		evidence[i].Value = note(evidence[i].Value)
	}
	item.Evidence = evidence
	return item
}

// imageFields names the fields that hold images, for the steward, who reads text only.
func imageFields(cases []LabeledCase) []string {
	seen := map[string]any{}
	for _, item := range cases {
		for _, img := range item.Images {
			seen[first(img.Name, "image")] = true
		}
	}
	return sortedKeys(seen)
}
