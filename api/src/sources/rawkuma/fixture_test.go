package rawkuma

import (
	"testing"
	"time"

	"github.com/diogovalentte/mantium/api/internal/testutil"
)

func TestFixtureMetadata(t *testing.T) {
	const mangaPath, chapterPath = "/series/fixture-story", "/series/fixture-story/chapter/12.5"
	server := testutil.Fixtures(t, map[string]string{
		mangaPath:               "manga.html",
		"/manga/fixture-story/": "manga.html",
		chapterPath:             "chapter.html",
		"/missing":              "empty.html",
		"/library":              "search.html",
	})
	old := siteURL.Get()
	siteURL.Set(server.URL)
	t.Cleanup(func() { siteURL.Set(old) })
	releasedAt := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	s := &Source{}

	// The old URL is replaced by the current one
	m, err := s.GetMangaMetadata(server.URL+"/manga/fixture-story/", "")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "Fixture Story" || m.Source != "rawkuma" || m.InternalID != "123" || m.URL != server.URL+mangaPath || len(m.CoverImg) == 0 || m.CoverImgURL != server.URL+"/cover.png" {
		t.Fatalf("unexpected manga: %+v", m)
	}
	if m.LastReleasedChapter == nil || m.LastReleasedChapter.Chapter != "12.5" || !m.LastReleasedChapter.UpdatedAt.Equal(releasedAt) {
		t.Fatalf("unexpected last chapter: %+v", m.LastReleasedChapter)
	}
	chapters, err := s.GetChaptersMetadata(m.URL, m.InternalID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chapters) != 2 || chapters[0].URL != server.URL+chapterPath || chapters[1].Chapter != "12" || chapters[1].Name != "Chapter 12" {
		t.Fatalf("unexpected chapters: %+v", chapters)
	}
	last, err := s.GetLastChapterMetadata(m.URL, m.InternalID)
	if err != nil {
		t.Fatal(err)
	}
	if last.Chapter != "12.5" {
		t.Fatalf("unexpected last chapter: %+v", last)
	}
	chapter, err := s.GetChapterMetadata(m.URL, m.InternalID, "12.5", server.URL+chapterPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if chapter.Chapter != "12.5" || chapter.URL != server.URL+chapterPath || !chapter.UpdatedAt.Equal(releasedAt) {
		t.Fatalf("unexpected chapter: %+v", chapter)
	}
	if _, err := s.GetMangaMetadata(server.URL+"/missing", ""); err == nil {
		t.Fatal("expected error for missing metadata")
	}
	// The limit is above the results, so it also has to stop asking for pages
	results, err := s.Search("Fixture", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Name != "Fixture Story" || results[0].LastChapter != "12.5" || results[0].URL != m.URL || results[0].Status != "Ongoing" {
		t.Fatalf("unexpected search: %+v", results)
	}
}
