package sources

import (
	"github.com/diogovalentte/mantium/api/src/db"
	"github.com/diogovalentte/mantium/api/src/util"
)

// UpdateRawkumaURLs rewrites the RawKuma URLs in the DB to the format of the site
// launched in 2026-12: /manga/<slug>/ to /series/<slug>, and
// /manga/<slug>/chapter-38.438284/ to /series/<slug>/chapter/38.
//
// The old URLs redirect, but a last read chapter with the old URL and a last released
// chapter with the new one would show the manga as unread, as the URLs differ.
func UpdateRawkumaURLs() error {
	contextError := "error updating the RawKuma URLs in DB"

	_db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(contextError, err)
	}
	tx, err := _db.Begin()
	if err != nil {
		return util.AddErrorContext(contextError, err)
	}
	defer tx.Rollback()

	// url is part of the primary key of mangas and chapters, so a row whose new
	// URL is taken is skipped, like when a source changes its domain.
	// The slug of a manga comes from its last released chapter if it has one: the old
	// site redirected renamed mangas, so the manga URL can have a slug that's gone.
	queries := []string{
		`
		WITH moving AS (
			SELECT DISTINCT ON (new_url) id, new_url
			FROM (
				SELECT m.id, REGEXP_REPLACE(m.url, '^(https?://[^/]+)/.*$', '\1/series/') || COALESCE(
					SUBSTRING(c.url FROM '^https?://[^/]+/manga/([^/]+)/chapter-'),
					SUBSTRING(m.url FROM '^https?://[^/]+/manga/([^/?#]+)')
				) AS new_url
				FROM mangas m
				LEFT JOIN chapters c ON c.manga_id = m.id AND c.type = 1
				WHERE m.source = 'rawkuma' AND m.url ~ '^https?://[^/]+/manga/[^/?#]+'
			) candidates
			WHERE NOT EXISTS (SELECT 1 FROM mangas other WHERE other.url = candidates.new_url)
			ORDER BY new_url, id
		)
		UPDATE mangas SET url = moving.new_url FROM moving WHERE mangas.id = moving.id
		`,
		`
		UPDATE mangas
		SET ignored_chapter_url = REGEXP_REPLACE(ignored_chapter_url, '^(https?://[^/]+)/manga/([^/]+)/.*$', '\1/series/\2/chapter/') || ignored_chapter
		WHERE source = 'rawkuma'
			AND ignored_chapter ~ '^[0-9]+(\.[0-9]+)?$'
			AND ignored_chapter_url ~ '^https?://[^/]+/manga/[^/]+/chapter-'
		`,
		`
		WITH moving AS (
			SELECT DISTINCT ON (new_url, type) id, new_url
			FROM (
				SELECT id, type, REGEXP_REPLACE(url, '^(https?://[^/]+)/manga/([^/]+)/.*$', '\1/series/\2/chapter/') || chapter AS new_url
				FROM chapters
				WHERE chapter ~ '^[0-9]+(\.[0-9]+)?$'
					AND url ~ '^https?://([^/]*\.)?rawkuma\.[^/]+/manga/[^/]+/chapter-'
			) candidates
			WHERE NOT EXISTS (
				SELECT 1 FROM chapters other
				WHERE other.url = candidates.new_url AND other.type = candidates.type
			)
			ORDER BY new_url, type, id
		)
		UPDATE chapters SET url = moving.new_url FROM moving WHERE chapters.id = moving.id
		`,
	}
	for _, query := range queries {
		if _, err := tx.Exec(query); err != nil {
			return util.AddErrorContext(contextError, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return util.AddErrorContext(contextError, err)
	}

	return nil
}
