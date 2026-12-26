package rawkuma

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/gocolly/colly/v2"

	"github.com/diogovalentte/mantium/api/src/errordefs"
	"github.com/diogovalentte/mantium/api/src/manga"
	"github.com/diogovalentte/mantium/api/src/sources/models"
	"github.com/diogovalentte/mantium/api/src/util"
)

// getPage visits a page and returns the API responses embedded in it.
// The site redirects the old URLs, like /manga/<slug>/, to the current ones.
func getPage(pageURL string, errNotFound error) ([]json.RawMessage, error) {
	c := newCollector()

	var responses []json.RawMessage
	var parseErr error
	c.OnResponse(func(r *colly.Response) {
		responses, parseErr = parsePayload(r.Body)
	})

	if err := c.Visit(pageURL); err != nil {
		if err.Error() == "Not Found" {
			return nil, errNotFound
		}
		return nil, util.AddErrorContext(fmt.Sprintf("error while visiting URL '%s'", pageURL), err)
	}

	return responses, parseErr
}

// getSeries returns a manga and its chapters, the newest first.
func getSeries(mangaURL string) (*seriesData, []*manga.Chapter, error) {
	if mangaURL == "" {
		return nil, nil, errordefs.ErrMangaHasNoIDOrURL
	}

	responses, err := getPage(mangaURL, errordefs.ErrMangaNotFound)
	if err != nil {
		return nil, nil, err
	}
	series := findSeries(responses)
	if series == nil {
		return nil, nil, errordefs.ErrMangaAttributesNotFound
	}

	chapters := []*manga.Chapter{}
	for _, data := range findChapters(responses) {
		chapter, err := data.toChapter(series.Slug)
		if err != nil {
			return nil, nil, util.AddErrorContext(errordefs.ErrChapterAttributesNotFound.Message, err)
		}
		chapters = append(chapters, chapter)
	}

	return series, chapters, nil
}

// GetMangaMetadata scrapes the manga page and return the manga data
func (s *Source) GetMangaMetadata(pageURL, _ string) (*manga.Manga, error) {
	errorContext := "error while getting manga metadata"

	series, chapters, err := getSeries(pageURL)
	if err != nil {
		return nil, util.AddErrorContext(errorContext, err)
	}
	if len(chapters) == 0 {
		return nil, util.AddErrorContext(errorContext, errordefs.ErrChapterNotFound)
	}

	mangaReturn := &manga.Manga{
		Source:              "rawkuma",
		URL:                 mangaURL(series.Slug),
		Name:                strings.TrimSpace(series.Title),
		InternalID:          series.ID.String(),
		LastReleasedChapter: chapters[0],
	}

	if series.CoverURL != "" {
		coverImg, resized, err := util.GetImageFromURL(series.CoverURL, 3, 1*time.Second)
		if err == nil {
			mangaReturn.CoverImgURL = series.CoverURL
			mangaReturn.CoverImgResized = resized
			mangaReturn.CoverImg = coverImg
		} else {
			util.LogCoverImageError(pageURL, series.CoverURL, err)
		}
	}

	return mangaReturn, nil
}

// Search searches for a manga by its name, the most viewed first.
func (s *Source) Search(term string, limit int) ([]*models.MangaSearchResult, error) {
	errorContext := "error while searching manga"
	results := []*models.MangaSearchResult{}
	seen := map[string]bool{}

	for page := 1; len(results) < limit; page++ {
		query := url.Values{"q": {term}, "sort": {"popular"}, "page": {fmt.Sprint(page)}}
		responses, err := getPage(siteURL.Get()+"/library?"+query.Encode(), errordefs.ErrMangaNotFound)
		if err != nil {
			return nil, util.AddErrorContext(errorContext, util.AddErrorContext("error performing search request", err))
		}

		newResults := false
		for _, series := range findSearchResults(responses) {
			if len(results) >= limit {
				break
			}
			if seen[series.Slug] {
				continue
			}
			seen[series.Slug] = true
			newResults = true

			result := &models.MangaSearchResult{
				Source:     "rawkuma",
				URL:        mangaURL(series.Slug),
				Name:       strings.TrimSpace(series.Title),
				CoverURL:   series.CoverURL,
				InternalID: series.ID.String(),
			}
			if result.CoverURL == "" {
				result.CoverURL = models.DefaultCoverImgURL
			}
			if series.Status != "" {
				result.Status = strings.ToUpper(series.Status[:1]) + series.Status[1:]
			}
			if len(series.LatestChapters) > 0 {
				result.LastChapter = series.LatestChapters[0].Number.String()
				result.LastChapterURL = chapterURL(series.Slug, result.LastChapter)
			}
			results = append(results, result)
		}
		if !newResults {
			break
		}
	}

	return results, nil
}
