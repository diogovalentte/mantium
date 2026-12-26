package rawkuma

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/diogovalentte/mantium/api/src/manga"
	"github.com/diogovalentte/mantium/api/src/util"
)

// maxPayloadDepth is deeper than any data used here, and stops a payload that references itself.
const maxPayloadDepth = 12

type seriesData struct {
	ID             json.Number   `json:"id"`
	Slug           string        `json:"slug"`
	Title          string        `json:"title"`
	CoverURL       string        `json:"coverUrl"`
	Status         string        `json:"status"`
	LatestChapters []chapterData `json:"latestChapters"`
}

type chapterData struct {
	Number      json.Number `json:"number"`
	PublishedAt string      `json:"publishedAt"`
}

func (c chapterData) toChapter(slug string) (*manga.Chapter, error) {
	number := c.Number.String()
	chapter := &manga.Chapter{
		URL:     chapterURL(slug, number),
		Chapter: number,
		Name:    "Chapter " + number,
		Type:    1,
	}
	if c.PublishedAt != "" {
		publishedAt, err := util.GetRFC3339Datetime(c.PublishedAt)
		if err != nil {
			return nil, err
		}
		chapter.UpdatedAt = publishedAt
	}

	return chapter, nil
}

func mangaURL(slug string) string {
	return fmt.Sprintf("%s/series/%s", siteURL.Get(), url.PathEscape(slug))
}

func chapterURL(slug, number string) string {
	return fmt.Sprintf("%s/chapter/%s", mangaURL(slug), number)
}

// parsePayload returns the API responses that Nuxt embeds in a page, in the
// __NUXT_DATA__ script. The page itself only has relative dates.
//
// The script is a flat JSON array: the numbers inside an object or array are the
// positions of its values in it. An array that starts with a string is a type
// wrapper, like ["Reactive", 1]. The first value has the responses in "data", each
// under a key generated on the site's build, so they're told apart by their content.
func parsePayload(body []byte) ([]json.RawMessage, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	script := doc.Find("script#__NUXT_DATA__").First().Text()
	if script == "" {
		return nil, fmt.Errorf("page has no __NUXT_DATA__")
	}

	decoder := json.NewDecoder(strings.NewReader(script))
	decoder.UseNumber() // keeps the chapter numbers as they're written, like 37.2
	var values []any
	if err := decoder.Decode(&values); err != nil {
		return nil, util.AddErrorContext("error decoding __NUXT_DATA__", err)
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("__NUXT_DATA__ is empty")
	}

	root, _ := values[0].(map[string]any)
	data, _ := resolve(values, root["data"], 0).(map[string]any)

	var responses []json.RawMessage
	for _, value := range data {
		response, ok := value.(map[string]any)
		if !ok {
			continue
		}
		raw, err := json.Marshal(response["data"])
		if err != nil {
			return nil, err
		}
		responses = append(responses, raw)
	}

	return responses, nil
}

// resolve returns the value a reference points to, with its own references resolved.
func resolve(values []any, reference any, depth int) any {
	number, ok := reference.(json.Number)
	if !ok || depth > maxPayloadDepth {
		return nil
	}
	// Negative references are constants like undefined
	index, err := number.Int64()
	if err != nil || index < 0 || index >= int64(len(values)) {
		return nil
	}

	switch value := values[index].(type) {
	case map[string]any:
		resolved := make(map[string]any, len(value))
		for key, item := range value {
			resolved[key] = resolve(values, item, depth+1)
		}
		return resolved
	case []any:
		if len(value) > 0 {
			if _, isWrapper := value[0].(string); isWrapper {
				if len(value) < 2 {
					return nil
				}
				return resolve(values, value[1], depth+1)
			}
		}
		resolved := make([]any, len(value))
		for i, item := range value {
			resolved[i] = resolve(values, item, depth+1)
		}
		return resolved
	default:
		return value
	}
}

// findSeries returns the series of a manga page.
func findSeries(responses []json.RawMessage) *seriesData {
	for _, response := range responses {
		var series seriesData
		if json.Unmarshal(response, &series) == nil && series.Slug != "" && series.Title != "" {
			return &series
		}
	}
	return nil
}

// findChapters returns the chapters of a manga page, the newest first.
func findChapters(responses []json.RawMessage) []chapterData {
	for _, response := range responses {
		var chapters []chapterData
		if json.Unmarshal(response, &chapters) == nil && len(chapters) > 0 && chapters[0].Number != "" && chapters[0].PublishedAt != "" {
			return chapters
		}
	}
	return nil
}

// findChapter returns the chapter of a chapter page, and the slug of its series.
func findChapter(responses []json.RawMessage) (*chapterData, string) {
	for _, response := range responses {
		var page struct {
			Series  seriesData  `json:"series"`
			Chapter chapterData `json:"chapter"`
		}
		if json.Unmarshal(response, &page) == nil && page.Series.Slug != "" && page.Chapter.Number != "" {
			return &page.Chapter, page.Series.Slug
		}
	}
	return nil, ""
}

// findSearchResults returns the series of a library page.
func findSearchResults(responses []json.RawMessage) []seriesData {
	for _, response := range responses {
		var series []seriesData
		if json.Unmarshal(response, &series) == nil && len(series) > 0 && series[0].Slug != "" && series[0].Title != "" {
			return series
		}
	}
	return nil
}
