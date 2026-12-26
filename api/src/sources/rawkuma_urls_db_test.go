//go:build db

package sources

import (
	"testing"

	"github.com/diogovalentte/mantium/api/internal/testutil"
	"github.com/diogovalentte/mantium/api/src/db"
)

func TestUpdateRawkumaURLs(t *testing.T) {
	testutil.Database(t)
	conn, err := db.OpenConn()
	if err != nil {
		t.Fatal(err)
	}

	setup := []string{
		`INSERT INTO multimangas (id, status) VALUES (1, 1)`,
		`INSERT INTO mangas (id, source, url, name, status, ignored_chapter, ignored_chapter_url) VALUES
			(1, 'rawkuma', 'https://rawkuma.net/manga/versus/', 'Versus', 1, '37.2', 'https://rawkuma.net/manga/versus/chapter-37.2.423880/'),
			(2, 'rawkuma', 'https://rawkuma.net/series/wavers', 'Wavers', 1, NULL, NULL),
			(3, 'rawkuma', 'https://rawkuma.net/manga/wavers', 'Wavers', 1, NULL, NULL),
			(4, 'mangahub', 'https://mangahub.io/manga/versus', 'Versus', 1, NULL, NULL),
			(5, 'rawkuma', 'https://rawkuma.net/manga/super-no-ura/', 'Renamed', 1, NULL, NULL)`,
		`INSERT INTO chapters (id, manga_id, multimanga_id, url, chapter, name, type) VALUES
			(1, 1, NULL, 'https://rawkuma.net/manga/versus/chapter-38.438284/', '38', 'Chapter 38', 1),
			(2, NULL, 1, 'https://rawkuma.net/manga/versus/chapter-37.2.423880/', '37.2', 'Chapter 37.2', 2),
			(3, 4, NULL, 'https://mangahub.io/manga/versus/chapter-38', '38', 'Chapter 38', 1),
			(4, 5, NULL, 'https://rawkuma.net/manga/suupaa-no-ura/chapter-68.438400/', '68', 'Chapter 68', 1)`,
	}
	for _, query := range setup {
		if _, err := conn.Exec(query); err != nil {
			t.Fatal(err)
		}
	}

	// The second run must not change anything
	for range 2 {
		if err := UpdateRawkumaURLs(); err != nil {
			t.Fatal(err)
		}
		for query, want := range map[string]string{
			`SELECT url FROM mangas WHERE id = 1`:                 "https://rawkuma.net/series/versus",
			`SELECT ignored_chapter_url FROM mangas WHERE id = 1`: "https://rawkuma.net/series/versus/chapter/37.2",
			`SELECT url FROM mangas WHERE id = 3`:                 "https://rawkuma.net/manga/wavers", // the new URL is taken
			`SELECT url FROM mangas WHERE id = 4`:                 "https://mangahub.io/manga/versus",
			`SELECT url FROM mangas WHERE id = 5`:                 "https://rawkuma.net/series/suupaa-no-ura",
			`SELECT url FROM chapters WHERE id = 1`:               "https://rawkuma.net/series/versus/chapter/38",
			`SELECT url FROM chapters WHERE id = 2`:               "https://rawkuma.net/series/versus/chapter/37.2",
			`SELECT url FROM chapters WHERE id = 3`:               "https://mangahub.io/manga/versus/chapter-38",
		} {
			var got string
			if err := conn.QueryRow(query).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("%s = %q, want %q", query, got, want)
			}
		}
	}
}
