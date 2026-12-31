package engine

import (
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/images"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	imageNotOpened = "the image could not be opened"
	imageLeftOut   = "not attached: a case holds a limited number of images"
	// imageChars is about how much text costs as many tokens as one image.
	imageChars = 4500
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
// and not its bytes as text.
func takeImages(item LabeledCase) LabeledCase {
	attached := append([]model.ImageEvidence{}, item.Images...)
	take := func(field string, value any) any {
		return replaceImages(value, func(link string) string {
			img := model.ImageEvidence{ID: ids.New("img"), Name: field, Alt: field, URL: strings.TrimSpace(link)}
			said, inline := link, !strings.HasPrefix(strings.ToLower(img.URL), "https://")
			if inline {
				hash, _ := canonical.Hash(img.URL)
				said = "attached image " + clipRunes(hash, 12)
				if _, err := images.Validate(img); err != nil {
					return said + " (" + imageNotOpened + ")"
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
	if len(attached) > 0 {
		item.Images = attached
	}
	return item
}

// replaceImages rewrites a text value, or the texts in a list, that hold an image.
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
	}
	return value
}

// openImages fetches the linked images of the cases once, so every agent and
// every try sees the same pictures. A link that fails is said to have failed:
// the case still runs without that picture.
func (f *Factory) openImages(cases []LabeledCase) []LabeledCase {
	type fetched struct {
		img model.ImageEvidence
		err error
	}
	opened := map[string]*fetched{}
	for _, item := range cases {
		for _, img := range item.Images {
			if strings.HasPrefix(strings.ToLower(img.URL), "https://") {
				opened[img.URL] = &fetched{img: img}
			}
		}
	}
	if len(opened) == 0 {
		return cases
	}
	policy := f.EgressPolicy()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, one := range opened {
		wg.Add(1)
		go func(one *fetched) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if one.img, one.err = images.Validate(one.img); one.err == nil {
				one.img, one.err = images.Snapshot(one.img, policy)
			}
		}(one)
	}
	wg.Wait()
	out := make([]LabeledCase, len(cases))
	for i, item := range cases {
		var kept []model.ImageEvidence
		failed := map[string]bool{}
		for _, img := range item.Images {
			one := opened[img.URL]
			if one != nil && one.err != nil {
				failed[img.URL] = true
				continue
			}
			if one != nil {
				img.URL, img.MIME, img.ByteSize, img.Source = one.img.URL, one.img.MIME, one.img.ByteSize, one.img.Source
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
	evidence := append([]InlineEvidence{}, item.Evidence...)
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
