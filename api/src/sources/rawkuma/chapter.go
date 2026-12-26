package rawkuma

import (
	"github.com/diogovalentte/mantium/api/src/errordefs"
	"github.com/diogovalentte/mantium/api/src/manga"
	"github.com/diogovalentte/mantium/api/src/util"
)

// GetChapterMetadata returns a chapter by its URL
func (s *Source) GetChapterMetadata(_, _, _, chapterURL, _ string) (*manga.Chapter, error) {
	errorContext := "error while getting metadata of chapter"

	if chapterURL == "" {
		return nil, util.AddErrorContext(errorContext, errordefs.ErrChapterHasNoChapterOrURL)
	}

	responses, err := getPage(chapterURL, errordefs.ErrChapterNotFound)
	if err != nil {
		return nil, util.AddErrorContext(errorContext, err)
	}
	data, slug := findChapter(responses)
	if data == nil {
		return nil, util.AddErrorContext(errorContext, errordefs.ErrChapterAttributesNotFound)
	}
	chapter, err := data.toChapter(slug)
	if err != nil {
		return nil, util.AddErrorContext(errorContext, util.AddErrorContext(errordefs.ErrChapterAttributesNotFound.Message, err))
	}

	return chapter, nil
}

// GetLastChapterMetadata scrapes the manga page and return the latest chapter
func (s *Source) GetLastChapterMetadata(mangaURL, _ string) (*manga.Chapter, error) {
	errorContext := "error while getting last chapter metadata"

	chapters, err := s.GetChaptersMetadata(mangaURL, "")
	if err != nil {
		return nil, util.AddErrorContext(errorContext, err)
	}
	if len(chapters) == 0 {
		return nil, util.AddErrorContext(errorContext, errordefs.ErrChapterNotFound)
	}

	return chapters[0], nil
}

// GetChaptersMetadata scrapes the manga page and return the chapters
func (s *Source) GetChaptersMetadata(mangaURL, _ string) ([]*manga.Chapter, error) {
	_, chapters, err := getSeries(mangaURL)
	if err != nil {
		return nil, util.AddErrorContext("error while getting chapters metadata", err)
	}

	return chapters, nil
}
