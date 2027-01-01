// Package manga implements the manga and chapter structs and methods
package manga

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/antchfx/htmlquery"
	"github.com/antchfx/xmlquery"
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	"github.com/gocolly/colly/v2"
	"github.com/google/uuid"

	"github.com/diogovalentte/mantium/api/src/config"
	"github.com/diogovalentte/mantium/api/src/db"
	"github.com/diogovalentte/mantium/api/src/errordefs"
	"github.com/diogovalentte/mantium/api/src/flaresolverr"
	"github.com/diogovalentte/mantium/api/src/util"
)

type (
	// ID is the ID of the manga/multimanga in the database, should not be manually set
	ID int
	// Status: user's status of the manga/multimanga, it can be:
	// 1 - Reading
	// 2 - Completed
	// 3 - On Hold
	// 4 - Dropped
	// 5 - Plan to Read
	Status int
)

const (
	// CustomMangaSource is the source of custom mangas.
	CustomMangaSource = "custom_manga"
	// UnknownChapter is the chapter of custom mangas tracked only by the chapter URL.
	UnknownChapter = "?"
	// CustomMangaURLPrefix is the prefix of the URL of custom mangas and its chapters when the URL is not provided by the user.
	CustomMangaURLPrefix = "http://custom_manga.com"
)

func (id ID) String() string {
	return fmt.Sprintf("%d", id)
}

// Manga is the interface for a manga
type Manga struct {
	// Source is the source of the manga, usually the domain of the website.
	// If source is the above CustomMangaSource const, it means the manga is a custom manga created by the user.
	// and without a source site.
	Source string
	// URL is the URL of the manga.
	// If custom manga doesn't have a URL provided by the user, it should be like above CustomMangaSource/<uuid>.
	URL string
	// Name is the name of the manga
	Name string
	// SearchNames should be the multimanga's mangas names.
	// Used for searching mangas by name.
	SearchNames []string
	// InteralID is a unique identifier for the manga in the source
	InternalID string
	// PreferredGroup is the preferred group that translates (and more) the manga.
	// Not all sources have multiple groups. Currently not used.
	PreferredGroup string
	// CoverImgURL is the URL of the cover image
	CoverImgURL string
	// LastReleasedChapter is the last chapter released by the source
	// If the custom manga has no more released chapter, it'll be equal to the LastReadChapter.
	LastReleasedChapter *Chapter
	// IgnoredChapter is a last released chapter the user marked as wrong, like a chapter
	// from another manga. While the manga's last released chapter is this one, the manga is
	// not a candidate to be its multimanga's current manga. Only Chapter and URL are set.
	IgnoredChapter *Chapter
	// LastReleasedChapterNameSelector is the selector used to find the last released chapter name in the source website
	LastReleasedChapterNameSelector *HTMLSelector
	// LastReleasedChapterURLSelector is the selector used to find the last released chapter URL in the source website
	LastReleasedChapterURLSelector *HTMLSelector
	// LastReadChapter is the last chapter read by the user
	// In a custom manga, this field represents the next manga the user should read
	// or, if it's equal to the last released chapter, the manga is considered read.
	LastReadChapter *Chapter
	// CoverImg is the cover image of the manga
	CoverImg []byte
	ID       ID
	Status   Status
	// When the manga is part of a multimanga, this field should be set to the multimanga ID
	MultiMangaID ID
	// CoverImgResized is true if the cover image was resized
	CoverImgResized bool
	// CoverImgFixed is true if the cover image is fixed. If true, the cover image will not be updated when updating the manga metadata.
	// It's used for when the cover image is manually set by the user.
	CoverImgFixed bool
	// LastReleasedChapterSelectorUseBrowser is true if the LastReleasedChapterNameSelector and LastReleasedChapterURLSelector should be used with a browser (Rod).
	LastReleasedChapterSelectorUseBrowser bool
	// LastReleasedChapterSelectorUseFlareSolverr is true if the page the selectors are applied to should be got through FlareSolverr.
	LastReleasedChapterSelectorUseFlareSolverr bool
	// CheckURL is the page the custom manga selectors are applied to, if it's not URL, see CustomMangaScraping.
	CheckURL string
}

func (m Manga) String() string {
	return fmt.Sprintf("Manga{ID: %d, Source: %s, URL: %s, Name: %s, SearchNames: %v, InternalID: %s, Status: %d, CoverImg: []byte, CoverImgResized: %v, CoverImgURL: %s, CoverImgFixed: %v, PreferredGroup: %s, MultiMangaID: %d, LastReleasedChapter: %s, LastReadChapter: %s, LastReleasedChapterNameSelector: %s, LastReleasedChapterURLSelector: %s, LastReleasedChapterSelectorUseBrowser: %v, LastReleasedChapterSelectorUseFlareSolverr: %v}",
		m.ID, m.Source, m.URL, m.Name, m.SearchNames, m.InternalID, m.Status, m.CoverImgResized, m.CoverImgURL, m.CoverImgFixed, m.PreferredGroup, m.MultiMangaID, m.LastReleasedChapter, m.LastReadChapter, m.LastReleasedChapterNameSelector, m.LastReleasedChapterURLSelector, m.LastReleasedChapterSelectorUseBrowser, m.LastReleasedChapterSelectorUseFlareSolverr)
}

func insertMangaIntoDB(m *Manga, tx *sql.Tx) (ID, error) {
	err := validateManga(m)
	if err != nil {
		return -1, err
	}

	var multiMangaID sql.NullInt32
	if m.MultiMangaID > 0 {
		multiMangaID = sql.NullInt32{Int32: int32(m.MultiMangaID), Valid: true}
	} else {
		multiMangaID = sql.NullInt32{Valid: false}
	}

	if m.LastReleasedChapterNameSelector == nil {
		m.LastReleasedChapterNameSelector = &HTMLSelector{}
	}
	if m.LastReleasedChapterURLSelector == nil {
		m.LastReleasedChapterURLSelector = &HTMLSelector{}
	}

	var mangaID ID
	err = tx.QueryRow(`
        INSERT INTO mangas
            (source, url, name, internal_id, status, cover_img, cover_img_resized, cover_img_url, cover_img_fixed, preferred_group, multimanga_id, last_released_chapter_name_selector, last_released_chapter_name_attribute, last_released_chapter_name_regex, last_released_chapter_name_get_first, last_released_chapter_url_selector, last_released_chapter_url_attribute, last_released_chapter_url_get_first, last_released_chapter_selector_use_browser, last_released_chapter_selector_use_flaresolverr, check_url)
        VALUES
            ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21)
        RETURNING
            id;
    `, m.Source, m.URL, m.Name, m.InternalID, m.Status, m.CoverImg, m.CoverImgResized, m.CoverImgURL, m.CoverImgFixed, m.PreferredGroup, multiMangaID, m.LastReleasedChapterNameSelector.Selector, m.LastReleasedChapterNameSelector.Attribute, m.LastReleasedChapterNameSelector.Regex, m.LastReleasedChapterNameSelector.GetFirst, m.LastReleasedChapterURLSelector.Selector, m.LastReleasedChapterURLSelector.Attribute, m.LastReleasedChapterURLSelector.GetFirst, m.LastReleasedChapterSelectorUseBrowser, m.LastReleasedChapterSelectorUseFlareSolverr, m.CheckURL).Scan(&mangaID)
	if err != nil {
		if err.Error() == `pq: duplicate key value violates unique constraint "mangas_pkey"` {
			return -1, errordefs.ErrMangaAlreadyInDB
		}
		return -1, err
	}

	if m.LastReleasedChapter != nil {
		err := upsertMangaChapter(mangaID, m.LastReleasedChapter, tx)
		if err != nil {
			if util.ErrorContains(err, `pq: duplicate key value violates unique constraint "chapters_pkey"`) {
				return -1, errordefs.ErrMangaAlreadyInDB // trying to add the same manga with different URL's (like klmanga.rs and klmanga.is), but they have the same chapter
			}
			return -1, err
		}
	}
	if m.LastReadChapter != nil {
		err := upsertMangaChapter(mangaID, m.LastReadChapter, tx)
		if err != nil {
			if util.ErrorContains(err, `pq: duplicate key value violates unique constraint "chapters_pkey"`) {
				return -1, errordefs.ErrMangaAlreadyInDB
			}
			return -1, err
		}
	}

	return mangaID, nil
}

// Will delete chapters too if the manga has chapters
// because of the foreign key constraint ON DELETE CASCADE
func deleteMangaDB(m *Manga, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}

	var result sql.Result
	if m.ID > 0 {
		result, err = tx.Exec(`
            DELETE FROM mangas
            WHERE id = $1;
        `, m.ID)
		if err != nil {
			return err
		}
	} else if m.URL != "" {
		result, err = tx.Exec(`
            DELETE FROM mangas
            WHERE url = $1;
        `, m.URL)
		if err != nil {
			return err
		}
	} else {
		return errordefs.ErrMangaHasNoIDOrURL
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errordefs.ErrMangaNotFoundDB
	}

	return nil
}

// UpsertChapterIntoDB updates the last read/released chapter in the database
// The chapter.Type field must be set
func (m *Manga) UpsertChapterIntoDB(chapter *Chapter) error {
	contextError := "error upserting chapter '%s' to manga '%s' into DB"

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, chapter, m), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, chapter, m), err)
	}

	err = upsertMangaChapter(m.ID, chapter, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, chapter, m), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, chapter, m), err)
	}
	if chapter.Type == 1 {
		m.LastReleasedChapter = chapter
	} else {
		m.LastReadChapter = chapter
	}

	return nil
}

// UpdateNameInDB updates the manga name in the database
func (m *Manga) UpdateNameInDB(name string) error {
	contextError := "error updating manga '%s' name to '%s' in DB"

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, name), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, name), err)
	}

	err = updateMangaNameDB(m, name, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m, name), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, name), err)
	}
	m.Name = name
	m.SearchNames = []string{name}

	return nil
}

func updateMangaNameDB(m *Manga, name string, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}

	var result sql.Result
	if m.ID > 0 {
		result, err = tx.Exec(`
            UPDATE mangas
            SET name = $1
            WHERE id = $2;
        `, name, m.ID)
		if err != nil {
			return err
		}
	} else if m.URL != "" {
		result, err = tx.Exec(`
            UPDATE mangas
            SET name = $1
            WHERE url = $2;
        `, name, m.URL)
		if err != nil {
			return err
		}
	} else {
		return errordefs.ErrMangaHasNoIDOrURL
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errordefs.ErrMangaNotFoundDB
	}

	return nil
}

// UpdateURLInDB updates the manga URL in the database
func (m *Manga) UpdateURLInDB(URL string) error {
	contextError := "error updating manga '%s' URL to '%s' in DB"

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}

	err = updateMangaURLDB(m, URL, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}
	m.URL = URL

	return nil
}

// UpdateCustomMangaURLInDB updates the manga URL in the database
func (m *Manga) UpdateCustomMangaURLInDB(URL string) error {
	contextError := "error updating custom manga '%s' URL to '%s' in DB"

	var chapter *Chapter
	var err error

	scraping := m.CustomMangaScraping()
	scraping.URL = URL
	if (scraping.NameSelector != nil || scraping.URLSelector != nil) && scraping.PageURL() != "" {
		chapter, err = GetCustomMangaLastReleasedChapter(scraping)
		if err != nil {
			return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
		}
	}

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}

	if chapter != nil {
		keepReleaseDateOfSameChapter(m.LastReleasedChapter, chapter)
		err = upsertMangaChapter(m.ID, chapter, tx)
		if err != nil {
			tx.Rollback()
			return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
		}
	}

	err = updateMangaURLDB(m, URL, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, URL), err)
	}
	m.URL = URL

	return nil
}

func updateMangaURLDB(m *Manga, URL string, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}

	var result sql.Result
	if m.ID > 0 {
		result, err = tx.Exec(`
            UPDATE mangas
            SET url = $1
            WHERE id = $2;
        `, URL, m.ID)
		if err != nil {
			return err
		}
	} else if m.URL != "" {
		result, err = tx.Exec(`
            UPDATE mangas
            SET url = $1
            WHERE url = $2;
        `, URL, m.URL)
		if err != nil {
			return err
		}
	} else {
		return errordefs.ErrMangaHasNoIDOrURL
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errordefs.ErrMangaNotFoundDB
	}

	return nil
}

// UpdateCoverImgInDB updates the manga cover image in the database.
// It doesn't care if the cover image is fixed or not.
func (m *Manga) UpdateCoverImgInDB(coverImg []byte, coverImgResized bool, coverImgURL string) error {
	contextError := "error updating manga '%s' cover image to URL '%s' or/and image with '%d' bytes in DB"

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, coverImgURL, len(coverImg)), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, coverImgURL, len(coverImg)), err)
	}

	err = updateMangaCoverImg(m, coverImg, coverImgResized, coverImgURL, m.CoverImgFixed, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m, coverImgURL, len(coverImg)), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, coverImgURL, len(coverImg)), err)
	}
	m.CoverImg = coverImg
	m.CoverImgResized = coverImgResized
	m.CoverImgURL = coverImgURL

	return nil
}

func updateMangaCoverImg(m *Manga, coverImg []byte, coverImgResized bool, coverImgURL string, fixed bool, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}

	var result sql.Result
	if m.ID > 0 {
		result, err = tx.Exec(`
            UPDATE mangas
            SET cover_img = $1, cover_img_resized = $2, cover_img_url = $3, cover_img_fixed = $4
            WHERE id = $5;
        `, coverImg, coverImgResized, coverImgURL, fixed, m.ID)
		if err != nil {
			return err
		}
	} else if m.URL != "" {
		result, err = tx.Exec(`
            UPDATE mangas
            SET cover_img = $1, cover_img_resized = $2, cover_img_url = $3, cover_img_fixed = $4
            WHERE url = $5;
        `, coverImg, coverImgResized, coverImgURL, fixed, m.URL)
		if err != nil {
			return err
		}
	} else {
		return errordefs.ErrMangaHasNoIDOrURL
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errordefs.ErrMangaNotFoundDB
	}

	return nil
}

// UpdateMangaMetadataDB updates the manga metadata in the database.
// It updates: the last released chapter (and its metadata), the manga name and cover image.
// The manga argument should have the ID or URL set to identify which manga to update.
// The other fields of the manga will be the new values for the manga in the database.
func UpdateMangaMetadataDB(m *Manga) error {
	contextError := "error updating manga '%s' metadata in DB"

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	err = updateMangaMetadata(m, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	return nil
}

func updateMangaMetadata(m *Manga, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}

	if m.LastReleasedChapter != nil {
		err = upsertMangaChapter(m.ID, m.LastReleasedChapter, tx)
		if err != nil {
			return err
		}
	}

	err = updateMangaNameDB(m, m.Name, tx)
	if err != nil {
		return err
	}

	if !m.CoverImgFixed {
		err = updateMangaCoverImg(m, m.CoverImg, m.CoverImgResized, m.CoverImgURL, m.CoverImgFixed, tx)
		if err != nil {
			return err
		}
	}

	return nil
}

// GetMangaDB gets a manga from the database by its ID or URL
func GetMangaDB(mangaID ID, mangaURL string) (*Manga, error) {
	contextError := "error getting manga with ID '%d' and URL '%s' from DB"

	db, err := db.OpenConn()
	if err != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, mangaID, mangaURL), err)
	}

	mangaGet, err := getMangaFromDB(mangaID, mangaURL, db)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, mangaID, mangaURL), errordefs.ErrMangaNotFoundDB)
		}
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, mangaID, mangaURL), err)
	}

	return mangaGet, nil
}

func getMangaFromDB(mangaID ID, mangaURL string, db *sql.DB) (*Manga, error) {
	var currentManga Manga
	var lastReleasedChapter, lastReadChapter Chapter

	var (
		lastReleasedChapterNameSelector, lastReleasedChapterNameAttribute, lastReleasedChapterNameRegex sql.NullString
		lastReleasedChapterURLSelector, lastReleasedChapterURLAttribute                                 sql.NullString
		lastReleasedChapterNameGetFirst, lastReleasedChapterURLGetFirst                                 sql.NullBool

		lastReleasedChapterURL, lastReleasedChapterChapter, lastReleasedChapterName, lastReleasedChapterInternalID sql.NullString
		lastReleasedChapterUpdatedAt                                                                               sql.NullTime
		lastReleasedChapterType, multiMangaID                                                                      sql.NullInt32

		lastReadChapterURL, lastReadChapterChapter, lastReadChapterName, lastReadChapterInternalID sql.NullString
		lastReadChapterUpdatedAt                                                                   sql.NullTime
		lastReadChapterType                                                                        sql.NullInt32
		lastReadChapterFromSourceSite                                                              sql.NullBool
	)
	if mangaID > 0 {
		query := `
            SELECT 
                mangas.id AS manga_id,
                mangas.source,
                mangas.url,
                mangas.name,
                mangas.internal_id,
                mangas.preferred_group,
                mangas.cover_img_url,
                mangas.cover_img,
                mangas.cover_img_resized,
                mangas.cover_img_fixed,
                mangas.status,
                mangas.multimanga_id AS multi_manga_id,
				mangas.last_released_chapter_name_selector,
				mangas.last_released_chapter_name_attribute,
				mangas.last_released_chapter_name_regex,
				mangas.last_released_chapter_name_get_first,
				mangas.last_released_chapter_url_selector,
				mangas.last_released_chapter_url_attribute,
				mangas.last_released_chapter_url_get_first,
				mangas.last_released_chapter_selector_use_browser,
				mangas.last_released_chapter_selector_use_flaresolverr,
				mangas.check_url,
                
                last_released_chapter.url AS last_released_chapter_url,
                last_released_chapter.chapter AS last_released_chapter,
                last_released_chapter.name AS last_released_chapter_name,
                last_released_chapter.internal_id AS last_released_chapter_internal_id,
                last_released_chapter.updated_at AS last_released_chapter_updated_at,
                last_released_chapter.type AS last_released_chapter_type,

                last_read_chapter.url AS last_read_chapter_url,
                last_read_chapter.chapter AS last_read_chapter,
                last_read_chapter.name AS last_read_chapter_name,
                last_read_chapter.internal_id AS last_read_chapter_internal_id,
                last_read_chapter.updated_at AS last_read_chapter_updated_at,
                last_read_chapter.type AS last_read_chapter_type,
                last_read_chapter.from_source_site AS last_read_chapter_from_source_site
            FROM 
                mangas
            LEFT JOIN 
                chapters AS last_released_chapter ON last_released_chapter.id = mangas.last_released_chapter
            LEFT JOIN 
                chapters AS last_read_chapter ON last_read_chapter.id = mangas.last_read_chapter
            WHERE
                mangas.id = $1;
        `
		err := db.QueryRow(query, mangaID).Scan(
			&currentManga.ID, &currentManga.Source, &currentManga.URL, &currentManga.Name,
			&currentManga.InternalID, &currentManga.PreferredGroup, &currentManga.CoverImgURL,
			&currentManga.CoverImg, &currentManga.CoverImgResized, &currentManga.CoverImgFixed, &currentManga.Status, &multiMangaID,

			&lastReleasedChapterNameSelector, &lastReleasedChapterNameAttribute, &lastReleasedChapterNameRegex, &lastReleasedChapterNameGetFirst,
			&lastReleasedChapterURLSelector, &lastReleasedChapterURLAttribute, &lastReleasedChapterURLGetFirst,
			&currentManga.LastReleasedChapterSelectorUseBrowser,
			&currentManga.LastReleasedChapterSelectorUseFlareSolverr,
			&currentManga.CheckURL,

			&lastReleasedChapterURL, &lastReleasedChapterChapter, &lastReleasedChapterName,
			&lastReleasedChapterInternalID, &lastReleasedChapterUpdatedAt, &lastReleasedChapterType,

			&lastReadChapterURL, &lastReadChapterChapter, &lastReadChapterName,
			&lastReadChapterInternalID, &lastReadChapterUpdatedAt, &lastReadChapterType, &lastReadChapterFromSourceSite,
		)
		currentManga.SearchNames = []string{currentManga.Name}
		if err != nil {
			if err == sql.ErrNoRows {
				return nil, errordefs.ErrMangaNotFoundDB
			}
			return nil, err
		}
	} else if mangaURL != "" {
		query := `
            SELECT 
                mangas.id AS manga_id,
                mangas.source,
                mangas.url,
                mangas.name,
                mangas.internal_id,
                mangas.preferred_group,
                mangas.cover_img_url,
                mangas.cover_img,
                mangas.cover_img_resized,
                mangas.cover_img_fixed,
                mangas.status,
                mangas.multimanga_id AS multi_manga_id,
				mangas.last_released_chapter_name_selector,
				mangas.last_released_chapter_name_attribute,
				mangas.last_released_chapter_name_regex,
				mangas.last_released_chapter_name_get_first,
				mangas.last_released_chapter_url_selector,
				mangas.last_released_chapter_url_attribute,
				mangas.last_released_chapter_url_get_first,
				mangas.last_released_chapter_selector_use_browser,
				mangas.last_released_chapter_selector_use_flaresolverr,
				mangas.check_url,
                
                last_released_chapter.url AS last_released_chapter_url,
                last_released_chapter.chapter AS last_released_chapter,
                last_released_chapter.name AS last_released_chapter_name,
                last_released_chapter.internal_id AS last_released_chapter_internal_id,
                last_released_chapter.updated_at AS last_released_chapter_updated_at,
                last_released_chapter.type AS last_released_chapter_type,

                last_read_chapter.url AS last_read_chapter_url,
                last_read_chapter.chapter AS last_read_chapter,
                last_read_chapter.name AS last_read_chapter_name,
                last_read_chapter.internal_id AS last_read_chapter_internal_id,
                last_read_chapter.updated_at AS last_read_chapter_updated_at,
                last_read_chapter.type AS last_read_chapter_type,
                last_read_chapter.from_source_site AS last_read_chapter_from_source_site
            FROM 
                mangas
            LEFT JOIN 
                chapters AS last_released_chapter ON last_released_chapter.id = mangas.last_released_chapter
            LEFT JOIN 
                chapters AS last_read_chapter ON last_read_chapter.id = mangas.last_read_chapter
            WHERE
                mangas.url = $1;
        `
		err := db.QueryRow(query, mangaURL).Scan(
			&currentManga.ID, &currentManga.Source, &currentManga.URL, &currentManga.Name,
			&currentManga.InternalID, &currentManga.PreferredGroup, &currentManga.CoverImgURL,
			&currentManga.CoverImg, &currentManga.CoverImgResized, &currentManga.CoverImgFixed, &currentManga.Status, &multiMangaID,

			&lastReleasedChapterNameSelector, &lastReleasedChapterNameAttribute, &lastReleasedChapterNameRegex, &lastReleasedChapterNameGetFirst,
			&lastReleasedChapterURLSelector, &lastReleasedChapterURLAttribute, &lastReleasedChapterURLGetFirst,
			&currentManga.LastReleasedChapterSelectorUseBrowser,
			&currentManga.LastReleasedChapterSelectorUseFlareSolverr,
			&currentManga.CheckURL,

			&lastReleasedChapterURL, &lastReleasedChapterChapter, &lastReleasedChapterName,
			&lastReleasedChapterInternalID, &lastReleasedChapterUpdatedAt, &lastReleasedChapterType,

			&lastReadChapterURL, &lastReadChapterChapter, &lastReadChapterName,
			&lastReadChapterInternalID, &lastReadChapterUpdatedAt, &lastReadChapterType, &lastReadChapterFromSourceSite,
		)
		currentManga.SearchNames = []string{currentManga.Name}
		if err != nil {
			if err == sql.ErrNoRows {
				return nil, errordefs.ErrMangaNotFoundDB
			}
			return nil, err
		}
	} else {
		return nil, errordefs.ErrMangaHasNoIDOrURL
	}

	if multiMangaID.Valid {
		currentManga.MultiMangaID = ID(multiMangaID.Int32)
	}

	if lastReleasedChapterNameSelector.Valid && lastReleasedChapterNameSelector.String != "" {
		currentManga.LastReleasedChapterNameSelector = &HTMLSelector{
			Selector:  lastReleasedChapterNameSelector.String,
			Attribute: lastReleasedChapterNameAttribute.String,
			Regex:     lastReleasedChapterNameRegex.String,
			GetFirst:  lastReleasedChapterNameGetFirst.Bool,
		}
	}
	if lastReleasedChapterURLSelector.Valid && lastReleasedChapterURLSelector.String != "" {
		currentManga.LastReleasedChapterURLSelector = &HTMLSelector{
			Selector:  lastReleasedChapterURLSelector.String,
			Attribute: lastReleasedChapterURLAttribute.String,
			GetFirst:  lastReleasedChapterURLGetFirst.Bool,
		}
	}

	if lastReleasedChapterURL.Valid {
		lastReleasedChapter.URL = lastReleasedChapterURL.String
		lastReleasedChapter.Chapter = lastReleasedChapterChapter.String
		lastReleasedChapter.Name = lastReleasedChapterName.String
		lastReleasedChapter.InternalID = lastReleasedChapterInternalID.String
		lastReleasedChapter.UpdatedAt = lastReleasedChapterUpdatedAt.Time
		lastReleasedChapter.Type = Type(lastReleasedChapterType.Int32)
		currentManga.LastReleasedChapter = &lastReleasedChapter
	}

	if lastReadChapterURL.Valid {
		lastReadChapter.URL = lastReadChapterURL.String
		lastReadChapter.Chapter = lastReadChapterChapter.String
		lastReadChapter.Name = lastReadChapterName.String
		lastReadChapter.InternalID = lastReadChapterInternalID.String
		lastReadChapter.UpdatedAt = lastReadChapterUpdatedAt.Time
		lastReadChapter.Type = Type(lastReadChapterType.Int32)
		lastReadChapter.FromSourceSite = lastReadChapterFromSourceSite.Bool
		currentManga.LastReadChapter = &lastReadChapter
	}

	err := validateManga(&currentManga)
	if err != nil {
		return nil, err
	}

	return &currentManga, nil
}

func getMangaIDByURL(url string) (ID, error) {
	contextError := "error getting manga ID by URL '%s' from DB"

	db, err := db.OpenConn()
	if err != nil {
		return -1, util.AddErrorContext(fmt.Sprintf(contextError, url), err)
	}

	var mangaID ID
	err = db.QueryRow(`
        SELECT id
        FROM mangas
        WHERE url = $1;
    `, url).Scan(&mangaID)
	if err != nil {
		if err == sql.ErrNoRows {
			return -1, util.AddErrorContext(fmt.Sprintf(contextError, url), errordefs.ErrMangaNotFoundDB)
		}
		return -1, util.AddErrorContext(fmt.Sprintf(contextError, url), err)
	}

	return mangaID, nil
}

// GetMangasWithoutMultiMangasDB gets all mangas from the database that are not part of a multimanga or are not custom mangas.
// Used only to get mangas to be transformed into multimangas.
func GetMangasWithoutMultiMangasDB(customManga bool) ([]*Manga, error) {
	contextError := "error getting mangas without multimangas from DB"

	db, err := db.OpenConn()
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	mangas := make([]*Manga, 0)
	if customManga {
		mangas, err = getMangasWithoutMultiMangasFromDB(db, true)
	} else {
		mangas, err = getMangasWithoutMultiMangasFromDB(db, false)
	}
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	return mangas, nil
}

func getMangasWithoutMultiMangasFromDB(db *sql.DB, customManga bool) ([]*Manga, error) {
	query := `
        SELECT 
            mangas.id AS manga_id,
            mangas.source,
            mangas.url,
            mangas.name,
            mangas.internal_id,
            mangas.preferred_group,
            mangas.cover_img_url,
            mangas.cover_img,
            mangas.cover_img_resized,
            mangas.status,
			mangas.last_released_chapter_name_selector,
			mangas.last_released_chapter_name_attribute,
			mangas.last_released_chapter_name_regex,
			mangas.last_released_chapter_name_get_first,
			mangas.last_released_chapter_url_selector,
			mangas.last_released_chapter_url_attribute,
			mangas.last_released_chapter_url_get_first,
			mangas.last_released_chapter_selector_use_browser,
			mangas.last_released_chapter_selector_use_flaresolverr,
			mangas.check_url,

            last_released_chapter.url AS last_released_chapter_url,
            last_released_chapter.chapter AS last_released_chapter,
            last_released_chapter.name AS last_released_chapter_name,
            last_released_chapter.internal_id AS last_released_chapter_internal_id,
            last_released_chapter.updated_at AS last_released_chapter_updated_at,
            last_released_chapter.type AS last_released_chapter_type,

            last_read_chapter.url AS last_read_chapter_url,
            last_read_chapter.chapter AS last_read_chapter,
            last_read_chapter.name AS last_read_chapter_name,
            last_read_chapter.internal_id AS last_read_chapter_internal_id,
            last_read_chapter.updated_at AS last_read_chapter_updated_at,
            last_read_chapter.type AS last_read_chapter_type,
			last_read_chapter.from_source_site AS last_read_chapter_from_source_site
        FROM 
            mangas
        LEFT JOIN 
            chapters AS last_released_chapter ON last_released_chapter.id = mangas.last_released_chapter
        LEFT JOIN 
            chapters AS last_read_chapter ON last_read_chapter.id = mangas.last_read_chapter
        WHERE
            mangas.multimanga_id is NULL
    `
	if customManga {
		query = query + " AND mangas.source = $1;"
	} else {
		query = query + " AND mangas.source <> $1;"
	}
	rows, err := db.Query(query, CustomMangaSource)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var mangas []*Manga
	for rows.Next() {
		var currentManga Manga
		var lastReadChapter, lastReleasedChapter Chapter

		var (
			lastReleasedChapterNameSelector, lastReleasedChapterNameAttribute, lastReleasedChapterNameRegex sql.NullString
			lastReleasedChapterURLSelector, lastReleasedChapterURLAttribute                                 sql.NullString
			lastReleasedChapterNameGetFirst, lastReleasedChapterURLGetFirst                                 sql.NullBool

			lastReleasedChapterURL, lastReleasedChapterChapter, lastReleasedChapterName, lastReleasedChapterInternalID sql.NullString
			lastReleasedChapterUpdatedAt                                                                               sql.NullTime
			lastReleasedChapterType                                                                                    sql.NullInt32

			lastReadChapterURL, lastReadChapterChapter, lastReadChapterName, lastReadChapterInternalID sql.NullString
			lastReadChapterUpdatedAt                                                                   sql.NullTime
			lastReadChapterType                                                                        sql.NullInt32
			lastReadChapterFromSourceSite                                                              sql.NullBool
		)

		err := rows.Scan(
			&currentManga.ID, &currentManga.Source, &currentManga.URL, &currentManga.Name,
			&currentManga.InternalID, &currentManga.PreferredGroup, &currentManga.CoverImgURL,
			&currentManga.CoverImg, &currentManga.CoverImgResized, &currentManga.Status,

			&lastReleasedChapterNameSelector, &lastReleasedChapterNameAttribute, &lastReleasedChapterNameRegex, &lastReleasedChapterNameGetFirst,
			&lastReleasedChapterURLSelector, &lastReleasedChapterURLAttribute, &lastReleasedChapterURLGetFirst,
			&currentManga.LastReleasedChapterSelectorUseBrowser,
			&currentManga.LastReleasedChapterSelectorUseFlareSolverr,
			&currentManga.CheckURL,

			&lastReleasedChapterURL, &lastReleasedChapterChapter, &lastReleasedChapterName,
			&lastReleasedChapterInternalID, &lastReleasedChapterUpdatedAt, &lastReleasedChapterType,

			&lastReadChapterURL, &lastReadChapterChapter, &lastReadChapterName,
			&lastReadChapterInternalID, &lastReadChapterUpdatedAt, &lastReadChapterType, &lastReadChapterFromSourceSite,
		)
		if err != nil {
			return nil, err
		}
		currentManga.SearchNames = []string{currentManga.Name}

		if lastReleasedChapterNameSelector.Valid && lastReleasedChapterNameSelector.String != "" {
			currentManga.LastReleasedChapterNameSelector = &HTMLSelector{
				Selector:  lastReleasedChapterNameSelector.String,
				Attribute: lastReleasedChapterNameAttribute.String,
				Regex:     lastReleasedChapterNameRegex.String,
				GetFirst:  lastReleasedChapterNameGetFirst.Bool,
			}
		}
		if lastReleasedChapterURLSelector.Valid && lastReleasedChapterURLSelector.String != "" {
			currentManga.LastReleasedChapterURLSelector = &HTMLSelector{
				Selector:  lastReleasedChapterURLSelector.String,
				Attribute: lastReleasedChapterURLAttribute.String,
				GetFirst:  lastReleasedChapterURLGetFirst.Bool,
			}
		}

		if lastReleasedChapterURL.Valid {
			lastReleasedChapter.URL = lastReleasedChapterURL.String
			lastReleasedChapter.Chapter = lastReleasedChapterChapter.String
			lastReleasedChapter.Name = lastReleasedChapterName.String
			lastReleasedChapter.InternalID = lastReleasedChapterInternalID.String
			lastReleasedChapter.UpdatedAt = lastReleasedChapterUpdatedAt.Time
			lastReleasedChapter.Type = Type(lastReleasedChapterType.Int32)
			currentManga.LastReleasedChapter = &lastReleasedChapter
		}

		if lastReadChapterURL.Valid {
			lastReadChapter.URL = lastReadChapterURL.String
			lastReadChapter.Chapter = lastReadChapterChapter.String
			lastReadChapter.Name = lastReadChapterName.String
			lastReadChapter.InternalID = lastReadChapterInternalID.String
			lastReadChapter.UpdatedAt = lastReadChapterUpdatedAt.Time
			lastReadChapter.Type = Type(lastReadChapterType.Int32)
			lastReadChapter.FromSourceSite = lastReadChapterFromSourceSite.Bool
			currentManga.LastReadChapter = &lastReadChapter
		}

		err = validateManga(&currentManga)
		if err != nil {
			return nil, err
		}

		mangas = append(mangas, &currentManga)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return mangas, nil
}

// GetCustomMangasDB gets all custom mangas from the database
func GetCustomMangasDB() ([]*Manga, error) {
	contextError := "error getting custom mangas from DB"

	db, err := db.OpenConn()
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	mangas, err := getCustomMangasFromDB(db)
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	return mangas, nil
}

func getCustomMangasFromDB(db *sql.DB) ([]*Manga, error) {
	query := `
        SELECT 
            mangas.id AS manga_id,
            mangas.source,
            mangas.url,
            mangas.name,
            mangas.internal_id,
            mangas.preferred_group,
            mangas.cover_img_url,
            mangas.cover_img,
            mangas.cover_img_resized,
            mangas.status,
			mangas.last_released_chapter_name_selector,
			mangas.last_released_chapter_name_attribute,
			mangas.last_released_chapter_name_regex,
			mangas.last_released_chapter_name_get_first,
			mangas.last_released_chapter_url_selector,
			mangas.last_released_chapter_url_attribute,
			mangas.last_released_chapter_url_get_first,
			mangas.last_released_chapter_selector_use_browser,
			mangas.last_released_chapter_selector_use_flaresolverr,
			mangas.check_url,
            
            last_released_chapter.url AS last_released_chapter_url,
            last_released_chapter.chapter AS last_released_chapter,
            last_released_chapter.name AS last_released_chapter_name,
            last_released_chapter.internal_id AS last_released_chapter_internal_id,
            last_released_chapter.updated_at AS last_released_chapter_updated_at,
            last_released_chapter.type AS last_released_chapter_type,

            last_read_chapter.url AS last_read_chapter_url,
            last_read_chapter.chapter AS last_read_chapter,
            last_read_chapter.name AS last_read_chapter_name,
            last_read_chapter.internal_id AS last_read_chapter_internal_id,
            last_read_chapter.updated_at AS last_read_chapter_updated_at,
            last_read_chapter.type AS last_read_chapter_type,
			last_read_chapter.from_source_site AS last_read_chapter_from_source_site
        FROM 
            mangas
        LEFT JOIN 
            chapters AS last_released_chapter ON last_released_chapter.id = mangas.last_released_chapter
        LEFT JOIN 
            chapters AS last_read_chapter ON last_read_chapter.id = mangas.last_read_chapter
        WHERE
            mangas.source = $1
        ;
    `
	rows, err := db.Query(query, CustomMangaSource)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var mangas []*Manga
	for rows.Next() {
		var currentManga Manga
		var lastReleasedChapter, lastReadChapter Chapter

		var (
			lastReleasedChapterNameSelector, lastReleasedChapterNameAttribute, lastReleasedChapterNameRegex sql.NullString
			lastReleasedChapterURLSelector, lastReleasedChapterURLAttribute                                 sql.NullString
			lastReleasedChapterNameGetFirst, lastReleasedChapterURLGetFirst                                 sql.NullBool

			lastReleasedChapterURL, lastReleasedChapterChapter, lastReleasedChapterName, lastReleasedChapterInternalID sql.NullString
			lastReleasedChapterUpdatedAt                                                                               sql.NullTime
			lastReleasedChapterType                                                                                    sql.NullInt32

			lastReadChapterURL, lastReadChapterChapter, lastReadChapterName, lastReadChapterInternalID sql.NullString
			lastReadChapterUpdatedAt                                                                   sql.NullTime
			lastReadChapterType                                                                        sql.NullInt32
			lastReadChapterFromSourceSite                                                              sql.NullBool
		)

		err := rows.Scan(
			&currentManga.ID, &currentManga.Source, &currentManga.URL, &currentManga.Name,
			&currentManga.InternalID, &currentManga.PreferredGroup, &currentManga.CoverImgURL,
			&currentManga.CoverImg, &currentManga.CoverImgResized, &currentManga.Status,

			&lastReleasedChapterNameSelector, &lastReleasedChapterNameAttribute, &lastReleasedChapterNameRegex, &lastReleasedChapterNameGetFirst,
			&lastReleasedChapterURLSelector, &lastReleasedChapterURLAttribute, &lastReleasedChapterURLGetFirst,
			&currentManga.LastReleasedChapterSelectorUseBrowser,
			&currentManga.LastReleasedChapterSelectorUseFlareSolverr,
			&currentManga.CheckURL,

			&lastReleasedChapterURL, &lastReleasedChapterChapter, &lastReleasedChapterName,
			&lastReleasedChapterInternalID, &lastReleasedChapterUpdatedAt, &lastReleasedChapterType,

			&lastReadChapterURL, &lastReadChapterChapter, &lastReadChapterName,
			&lastReadChapterInternalID, &lastReadChapterUpdatedAt, &lastReadChapterType, &lastReadChapterFromSourceSite,
		)
		if err != nil {
			return nil, err
		}

		currentManga.SearchNames = []string{currentManga.Name}

		if lastReleasedChapterNameSelector.Valid && lastReleasedChapterNameSelector.String != "" {
			currentManga.LastReleasedChapterNameSelector = &HTMLSelector{
				Selector:  lastReleasedChapterNameSelector.String,
				Attribute: lastReleasedChapterNameAttribute.String,
				Regex:     lastReleasedChapterNameRegex.String,
				GetFirst:  lastReleasedChapterNameGetFirst.Bool,
			}
		}
		if lastReleasedChapterURLSelector.Valid && lastReleasedChapterURLSelector.String != "" {
			currentManga.LastReleasedChapterURLSelector = &HTMLSelector{
				Selector:  lastReleasedChapterURLSelector.String,
				Attribute: lastReleasedChapterURLAttribute.String,
				GetFirst:  lastReleasedChapterURLGetFirst.Bool,
			}
		}

		if lastReleasedChapterURL.Valid {
			lastReleasedChapter.URL = lastReleasedChapterURL.String
			lastReleasedChapter.Chapter = lastReleasedChapterChapter.String
			lastReleasedChapter.Name = lastReleasedChapterName.String
			lastReleasedChapter.InternalID = lastReleasedChapterInternalID.String
			lastReleasedChapter.UpdatedAt = lastReleasedChapterUpdatedAt.Time
			lastReleasedChapter.Type = Type(lastReleasedChapterType.Int32)
			currentManga.LastReleasedChapter = &lastReleasedChapter
		}

		if lastReadChapterURL.Valid {
			lastReadChapter.URL = lastReadChapterURL.String
			lastReadChapter.Chapter = lastReadChapterChapter.String
			lastReadChapter.Name = lastReadChapterName.String
			lastReadChapter.InternalID = lastReadChapterInternalID.String
			lastReadChapter.UpdatedAt = lastReadChapterUpdatedAt.Time
			lastReadChapter.Type = Type(lastReadChapterType.Int32)
			lastReadChapter.FromSourceSite = lastReadChapterFromSourceSite.Bool
			currentManga.LastReadChapter = &lastReadChapter
		}

		err = validateManga(&currentManga)
		if err != nil {
			return nil, err
		}

		mangas = append(mangas, &currentManga)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return mangas, nil
}

func GetLibraryStats() (map[string]int, error) {
	contextError := "error getting library stats"

	db, err := db.OpenConn()
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	stats, err := getLibraryStatsFromDB(db)
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	return stats, nil
}

func getLibraryStatsFromDB(db *sql.DB) (map[string]int, error) {
	query := `
        SELECT
            COUNT(*) AS total_mangas, 
            status
        FROM
            multimangas
        GROUP BY
            status
        ;
    `
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	stats := make(map[string]int)

	for rows.Next() {
		var totalMangas, statusInt int

		err := rows.Scan(&totalMangas, &statusInt)
		if err != nil {
			return nil, err
		}

		status, err := getStatusStr(statusInt)
		if err != nil {
			return nil, err
		}

		stats[status] = totalMangas
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Every manga, custom or not, belongs to a multimanga, so only multimangas are counted.
	query = `
        SELECT
            last_read_chapter.chapter,
            last_read_chapter.url,
            last_released_chapter.chapter,
            last_released_chapter.url
        FROM
            multimangas
        JOIN
            mangas ON mangas.id = multimangas.current_manga
        LEFT JOIN
            chapters AS last_read_chapter ON last_read_chapter.id = multimangas.last_read_chapter
        LEFT JOIN
            chapters AS last_released_chapter ON last_released_chapter.id = mangas.last_released_chapter
        ;
    `
	rows, err = db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var unread, total int
	for rows.Next() {
		var lastRead, lastReadURL, lastReleased, lastReleasedURL sql.NullString
		err := rows.Scan(&lastRead, &lastReadURL, &lastReleased, &lastReleasedURL)
		if err != nil {
			return nil, err
		}
		total++
		if IsUnreadChapter(lastRead.String, lastReadURL.String, lastReleased.String, lastReleasedURL.String) {
			unread++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	stats["Unread"] = unread
	stats["Total"] = total
	stats["Read"] = total - unread

	return stats, nil
}

func (m *Manga) UpdateSourceInDB(source string) error {
	contextError := "error updating manga '%s' source to '%s' in DB"

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, source), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, source), err)
	}

	err = updateMangaSourceDB(m, source, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m, source), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, source), err)
	}
	m.Source = source

	return nil
}

func updateMangaSourceDB(m *Manga, source string, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}

	var result sql.Result
	if m.ID > 0 {
		result, err = tx.Exec(`
            UPDATE mangas
            SET source = $1
            WHERE id = $2;
        `, source, m.ID)
		if err != nil {
			return err
		}
	} else if m.URL != "" {
		result, err = tx.Exec(`
            UPDATE mangas
            SET source = $1
            WHERE url = $2;
        `, source, m.URL)
		if err != nil {
			return err
		}
	} else {
		return errordefs.ErrMangaHasNoIDOrURL
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errordefs.ErrMangaNotFoundDB
	}

	return nil
}

func (m *Manga) UpdateLastReleasedChapterSelectorsInDB(nameSelector, URLSelector *HTMLSelector, useBrowser, useFlareSolverr bool) error {
	var chapter *Chapter
	var err error

	contextError := "error updating manga '%s' chapter name selector to '%s' and URL selector to '%s' in DB"
	emptySelectors := (nameSelector == nil || nameSelector.Selector == "") &&
		(URLSelector == nil || URLSelector.Selector == "")
	if !emptySelectors {
		scraping := m.CustomMangaScraping()
		scraping.NameSelector, scraping.URLSelector, scraping.UseBrowser, scraping.UseFlareSolverr = nameSelector, URLSelector, useBrowser, useFlareSolverr
		chapter, err = GetCustomMangaLastReleasedChapter(scraping)
		if err != nil {
			return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
		}
	}

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
	}

	err = updateMangaLastReleasedChapterSelectorDB(m, nameSelector, URLSelector, useBrowser, useFlareSolverr, m.CheckURL, tx)
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
	}

	if !emptySelectors {
		keepReleaseDateOfSameChapter(m.LastReleasedChapter, chapter)
		err = upsertMangaChapter(m.ID, chapter, tx)
		if err != nil {
			tx.Rollback()
			return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
		}
		m.LastReleasedChapter = chapter
	} else {
		if m.LastReleasedChapter != nil {
			err = deleteMangaChapter(m.ID, m.LastReleasedChapter, tx)
			if err != nil {
				tx.Rollback()
				return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
			}
			m.LastReleasedChapter = nil
		}
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m, nameSelector, URLSelector), err)
	}
	m.LastReleasedChapterNameSelector = nameSelector
	m.LastReleasedChapterURLSelector = URLSelector

	return nil
}

// CustomMangaUpdate holds the new values of a custom manga, see Manga.UpdateCustomMangaInDB.
type CustomMangaUpdate struct {
	Name string
	// URL is the manga URL. If empty, the manga has no URL.
	URL                       string
	NameSelector, URLSelector *HTMLSelector
	UseBrowser                bool
	UseFlareSolverr           bool
	// CheckURL is the page the selectors are applied to, if it's not URL. Optional.
	CheckURL        string
	CoverImg        []byte
	CoverImgURL     string
	CoverImgResized bool
	// UpdateCoverImg tells if CoverImg, CoverImgURL and CoverImgResized should be saved.
	UpdateCoverImg bool
}

// UpdateCustomMangaInDB updates all the custom manga fields at once.
// If the URL or selectors changed, the last released chapter is got from the page using
// the new URL and selectors before saving anything, so an invalid combination saves nothing.
func (m *Manga) UpdateCustomMangaInDB(update CustomMangaUpdate) error {
	contextError := "error updating custom manga '%s' in DB"

	if update.NameSelector != nil && update.NameSelector.Selector == "" {
		update.NameSelector = nil
	}
	if update.URLSelector != nil && update.URLSelector.Selector == "" {
		update.URLSelector = nil
	}
	if update.URLSelector != nil {
		update.URLSelector.Regex = ""
	}
	hasSelectors := update.NameSelector != nil || update.URLSelector != nil

	currentURL := m.URL
	if strings.HasPrefix(currentURL, CustomMangaURLPrefix) {
		currentURL = ""
	}
	newURL := update.URL
	if newURL == "" {
		if hasSelectors && update.CheckURL == "" {
			return util.AddErrorContext(fmt.Sprintf(contextError, m), errNoPageToScrape)
		}
		newURL = m.URL
		if currentURL != "" {
			newURL = CustomMangaURLPrefix + "/" + uuid.New().String()
		}
	}

	trackingChanged := update.URL != currentURL ||
		!sameSelector(update.NameSelector, m.LastReleasedChapterNameSelector) ||
		!sameSelector(update.URLSelector, m.LastReleasedChapterURLSelector) ||
		update.UseBrowser != m.LastReleasedChapterSelectorUseBrowser ||
		update.UseFlareSolverr != m.LastReleasedChapterSelectorUseFlareSolverr ||
		update.CheckURL != m.CheckURL

	var chapter *Chapter
	var err error
	if trackingChanged && hasSelectors {
		chapter, err = GetCustomMangaLastReleasedChapter(CustomMangaScraping{
			URL:             newURL,
			CheckURL:        update.CheckURL,
			NameSelector:    update.NameSelector,
			URLSelector:     update.URLSelector,
			UseBrowser:      update.UseBrowser,
			UseFlareSolverr: update.UseFlareSolverr,
		})
		if err != nil {
			return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
		}
	}

	db, err := db.OpenConn()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	tx, err := db.Begin()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	err = func() error {
		if update.Name != m.Name {
			if err := updateMangaNameDB(m, update.Name, tx); err != nil {
				return err
			}
		}
		if newURL != m.URL {
			if err := updateMangaURLDB(m, newURL, tx); err != nil {
				return err
			}
		}
		if trackingChanged {
			if err := updateMangaLastReleasedChapterSelectorDB(m, update.NameSelector, update.URLSelector, update.UseBrowser, update.UseFlareSolverr, update.CheckURL, tx); err != nil {
				return err
			}
			if chapter != nil {
				keepReleaseDateOfSameChapter(m.LastReleasedChapter, chapter)
				if err := upsertMangaChapter(m.ID, chapter, tx); err != nil {
					return err
				}
			} else if !hasSelectors && m.LastReleasedChapter != nil {
				if err := deleteMangaChapter(m.ID, m.LastReleasedChapter, tx); err != nil {
					return err
				}
			}
		}
		if update.UpdateCoverImg {
			if err := updateMangaCoverImg(m, update.CoverImg, update.CoverImgResized, update.CoverImgURL, true, tx); err != nil {
				return err
			}
		}
		return nil
	}()
	if err != nil {
		tx.Rollback()
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	err = tx.Commit()
	if err != nil {
		return util.AddErrorContext(fmt.Sprintf(contextError, m), err)
	}

	m.Name = update.Name
	m.SearchNames = []string{update.Name}
	m.URL = newURL
	if trackingChanged {
		m.LastReleasedChapterNameSelector = update.NameSelector
		m.LastReleasedChapterURLSelector = update.URLSelector
		m.LastReleasedChapterSelectorUseBrowser = update.UseBrowser
		m.LastReleasedChapterSelectorUseFlareSolverr = update.UseFlareSolverr
		m.CheckURL = update.CheckURL
		if chapter != nil || !hasSelectors {
			m.LastReleasedChapter = chapter
		}
	}
	if update.UpdateCoverImg {
		m.CoverImg = update.CoverImg
		m.CoverImgURL = update.CoverImgURL
		m.CoverImgResized = update.CoverImgResized
		m.CoverImgFixed = true
	}

	return nil
}

// SameLastReleasedChapterTracking tells if two custom mangas get the last released chapter
// the same way: same URLs, selectors and use of the browser and FlareSolverr.
func (m *Manga) SameLastReleasedChapterTracking(other *Manga) bool {
	return m.URL == other.URL &&
		sameSelector(m.LastReleasedChapterNameSelector, other.LastReleasedChapterNameSelector) &&
		sameSelector(m.LastReleasedChapterURLSelector, other.LastReleasedChapterURLSelector) &&
		m.LastReleasedChapterSelectorUseBrowser == other.LastReleasedChapterSelectorUseBrowser &&
		m.LastReleasedChapterSelectorUseFlareSolverr == other.LastReleasedChapterSelectorUseFlareSolverr &&
		m.CheckURL == other.CheckURL
}

// sameSelector tells if two selectors are equal. An empty selector is the same as no selector.
func sameSelector(a, b *HTMLSelector) bool {
	if a == nil || a.Selector == "" {
		return b == nil || b.Selector == ""
	}
	if b == nil {
		return false
	}
	return *a == *b
}

func updateMangaLastReleasedChapterSelectorDB(m *Manga, nameSelector, URLSelector *HTMLSelector, useBrowser, useFlareSolverr bool, checkURL string, tx *sql.Tx) error {
	err := validateManga(m)
	if err != nil {
		return err
	}
	if useBrowser && useFlareSolverr {
		return errBrowserAndFlareSolverr
	}

	if nameSelector == nil {
		nameSelector = &HTMLSelector{}
	}
	if URLSelector == nil {
		URLSelector = &HTMLSelector{}
	}

	var result sql.Result
	if m.ID > 0 {
		result, err = tx.Exec(`
            UPDATE mangas
            SET
				last_released_chapter_name_selector = $1,
				last_released_chapter_name_attribute = $2,
				last_released_chapter_name_regex = $3,
				last_released_chapter_name_get_first = $4,
				last_released_chapter_url_selector = $5,
				last_released_chapter_url_attribute = $6,
				last_released_chapter_url_get_first = $7,
				last_released_chapter_selector_use_browser = $8,
				last_released_chapter_selector_use_flaresolverr = $9,
				check_url = $10
            WHERE id = $11;
        `, nameSelector.Selector, nameSelector.Attribute, nameSelector.Regex, nameSelector.GetFirst,
			URLSelector.Selector, URLSelector.Attribute, URLSelector.GetFirst, useBrowser, useFlareSolverr, checkURL, m.ID)
		if err != nil {
			return err
		}
	} else if m.URL != "" {
		result, err = tx.Exec(`
            UPDATE mangas
            SET
				last_released_chapter_name_selector = $1,
				last_released_chapter_name_attribute = $2,
				last_released_chapter_name_regex = $3,
				last_released_chapter_name_get_first = $4,
				last_released_chapter_url_selector = $5,
				last_released_chapter_url_attribute = $6,
				last_released_chapter_url_get_first = $7,
				last_released_chapter_selector_use_browser = $8,
				last_released_chapter_selector_use_flaresolverr = $9,
				check_url = $10
            WHERE url = $11;
        `, nameSelector.Selector, nameSelector.Attribute, nameSelector.Regex, nameSelector.GetFirst,
			URLSelector.Selector, URLSelector.Attribute, URLSelector.GetFirst, useBrowser, useFlareSolverr, checkURL, m.URL)
		if err != nil {
			return err
		}
	} else {
		return errordefs.ErrMangaHasNoIDOrURL
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errordefs.ErrMangaNotFoundDB
	}

	return nil
}

// validateManga should be used every time the API interacts with the mangas table in the database
func validateManga(m *Manga) error {
	contextError := "error validating manga"

	if m == nil {
		return util.AddErrorContext(contextError, fmt.Errorf("manga is nil"))
	}

	if m.Source == "" {
		return util.AddErrorContext(contextError, fmt.Errorf("manga source is empty"))
	}
	if m.Name == "" {
		return util.AddErrorContext(contextError, fmt.Errorf("manga name is empty"))
	}
	if m.CoverImg == nil {
		return util.AddErrorContext(contextError, fmt.Errorf("manga cover image is nil"))
	}
	if m.LastReleasedChapterSelectorUseBrowser && m.LastReleasedChapterSelectorUseFlareSolverr {
		return util.AddErrorContext(contextError, errBrowserAndFlareSolverr)
	}

	if m.LastReleasedChapter != nil {
		err := validateChapter(m.LastReleasedChapter)
		if err != nil {
			return util.AddErrorContext(contextError+" last released chapter", err)
		}
	}
	if m.LastReadChapter != nil {
		err := validateChapter(m.LastReadChapter)
		if err != nil {
			return util.AddErrorContext(contextError+" last read chapter", err)
		}
	}

	return nil
}

func ValidateStatus(status Status) error {
	if status < 1 || status > 5 {
		return fmt.Errorf("status should be >= 1 && <= 5, instead it's %d", status)
	}

	return nil
}

// isSameNameDifferentChapter tells if the last read and last released chapters,
// which have the same name, are different chapters, so the last released wasn't read.
// Every chapter of a custom manga tracked only by the chapter URL has the same name,
// and a source can release a chapter with the same name as the previous one, so the
// URLs decide. The URLs are only compared when they're from the same site: a
// multimanga's last read chapter can come from another of its sources, with
// another URL for the same chapter. Only to show the manga as unread: new chapter
// detection and notifications don't use it.
func isSameNameDifferentChapter(name, lastReadURL, lastReleasedURL string) bool {
	if name == UnknownChapter {
		return lastReadURL != lastReleasedURL
	}
	if lastReadURL == "" || lastReleasedURL == "" || lastReadURL == lastReleasedURL {
		return false
	}
	return urlHostname(lastReadURL) != "" && urlHostname(lastReadURL) == urlHostname(lastReleasedURL)
}

func urlHostname(rawURL string) string {
	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsedURL.Hostname())
}

// IsUnreadChapter tells if the last released chapter wasn't read yet.
// It's the same rule used by the dashboard (is_unread_chapter), keep them in sync.
func IsUnreadChapter(lastRead, lastReadURL, lastReleased, lastReleasedURL string) bool {
	if lastReleased == "" {
		return false
	}
	if lastRead == lastReleased {
		return isSameNameDifferentChapter(lastReleased, lastReadURL, lastReleasedURL)
	}
	lastReadNumber, err := strconv.ParseFloat(lastRead, 64)
	if err != nil {
		return true
	}
	lastReleasedNumber, err := strconv.ParseFloat(lastReleased, 64)
	if err != nil {
		return true
	}

	return lastReadNumber < lastReleasedNumber
}

// FilterUnreadChapterMangas filters a list of mangas to return
// mangas where the last released chapter is different from the
// last read chapter
func FilterUnreadChapterMangas(mangas []*Manga) []*Manga {
	unreadChapterMangas := []*Manga{}

	for _, manga := range mangas {
		if manga.LastReleasedChapter != nil && manga.LastReadChapter != nil {
			if manga.LastReleasedChapter.Chapter != manga.LastReadChapter.Chapter ||
				isSameNameDifferentChapter(manga.LastReleasedChapter.Chapter, manga.LastReadChapter.URL, manga.LastReleasedChapter.URL) {
				unreadChapterMangas = append(unreadChapterMangas, manga)
			}
		} else if manga.LastReleasedChapter != nil && manga.LastReadChapter == nil {
			unreadChapterMangas = append(unreadChapterMangas, manga)
		} else if (manga.LastReleasedChapter == nil && manga.LastReadChapter != nil) && manga.Source != CustomMangaSource {
			unreadChapterMangas = append(unreadChapterMangas, manga)
		}
	}

	return unreadChapterMangas
}

// SortMangasByLastReleasedChapterUpdatedAt sorts a list of mangas
// by their last released chapter updated at property, desc
func SortMangasByLastReleasedChapterUpdatedAt(mangas []*Manga) {
	sort.Slice(mangas, func(i, j int) bool {
		iChapter := mangas[i].LastReleasedChapter
		jChapter := mangas[j].LastReleasedChapter

		if iChapter == nil {
			if mangas[i].Source == CustomMangaSource {
				if mangas[i].LastReadChapter == nil {
					return false
				}
				iChapter = mangas[i].LastReadChapter
			} else {
				return false
			}
		}

		if jChapter == nil {
			if mangas[j].Source == CustomMangaSource {
				if mangas[j].LastReadChapter == nil {
					return true
				}
				jChapter = mangas[j].LastReadChapter
			} else {
				return true
			}
		}

		if iChapter.UpdatedAt.IsZero() && !jChapter.UpdatedAt.IsZero() {
			return true
		}
		if jChapter.UpdatedAt.IsZero() && !iChapter.UpdatedAt.IsZero() {
			return false
		}

		return iChapter.UpdatedAt.After(jChapter.UpdatedAt)
	})
}

func getStatusStr(status int) (string, error) {
	switch status {
	case 1:
		return "Reading", nil
	case 2:
		return "Completed", nil
	case 3:
		return "On Hold", nil
	case 4:
		return "Dropped", nil
	case 5:
		return "Plan to Read", nil
	default:
		return "i", fmt.Errorf("invalid status: %d", status)
	}
}

// HTMLSelector is used to select an element from an HTML document
type HTMLSelector struct {
	GetFirst  bool   `json:"GetFirst"`
	Selector  string `json:"Selector" binding:"required"`
	Attribute string `json:"Attribute"`
	Regex     string `json:"Regex"`
}

func (s HTMLSelector) String() string {
	return fmt.Sprintf("HTMLSelector{Selector: %s, Attr: %s, Regex: %s, GetFirst: %t}", s.Selector, s.Attribute, s.Regex, s.GetFirst)
}

// CustomMangaScraping is how the chapters of a custom manga are got from a page.
type CustomMangaScraping struct {
	// URL is the manga URL. Chapters found only by their name get a placeholder URL made from it,
	// so it identifies the manga's chapters even when another page is scraped.
	URL string
	// CheckURL is the page scraped instead of URL, like an RSS feed or a chapters list. Optional.
	CheckURL     string
	NameSelector *HTMLSelector
	URLSelector  *HTMLSelector
	UseBrowser   bool
	// UseFlareSolverr gets the page through FlareSolverr, for sites behind Cloudflare. It can't be used with UseBrowser.
	UseFlareSolverr bool
}

func (s CustomMangaScraping) String() string {
	return fmt.Sprintf("CustomMangaScraping{URL: %s, CheckURL: %s, NameSelector: %s, URLSelector: %s, UseBrowser: %t, UseFlareSolverr: %t}", s.URL, s.CheckURL, s.NameSelector, s.URLSelector, s.UseBrowser, s.UseFlareSolverr)
}

// PageURL returns the page the selectors are applied to: CheckURL, or else URL. It's empty
// if neither is a real page, like a custom manga without URL.
func (s CustomMangaScraping) PageURL() string {
	if s.CheckURL != "" {
		return s.CheckURL
	}
	if strings.HasPrefix(s.URL, CustomMangaURLPrefix) {
		return ""
	}
	return s.URL
}

// CustomMangaScraping returns how the manga's chapters are got. Empty selectors are nil.
func (m *Manga) CustomMangaScraping() CustomMangaScraping {
	s := CustomMangaScraping{
		URL:             m.URL,
		CheckURL:        m.CheckURL,
		UseBrowser:      m.LastReleasedChapterSelectorUseBrowser,
		UseFlareSolverr: m.LastReleasedChapterSelectorUseFlareSolverr,
	}
	if m.LastReleasedChapterNameSelector != nil && m.LastReleasedChapterNameSelector.Selector != "" {
		s.NameSelector = m.LastReleasedChapterNameSelector
	}
	if m.LastReleasedChapterURLSelector != nil && m.LastReleasedChapterURLSelector.Selector != "" {
		s.URLSelector = m.LastReleasedChapterURLSelector
	}
	return s
}

// GetCustomMangaLastReleasedChapter gets the last released chapter of a custom manga
func GetCustomMangaLastReleasedChapter(s CustomMangaScraping) (*Chapter, error) {
	contextError := fmt.Sprintf("error getting custom manga last released chapter from source with %s", s)

	if s.NameSelector == nil && s.URLSelector == nil {
		return nil, util.AddErrorContext(contextError, fmt.Errorf("both manga last released chapter selectors are nil"))
	}
	page, err := getCustomMangaPage(s)
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	chapter, err := lastReleasedChapterFromPage(page, s.URL, s.NameSelector, s.URLSelector)
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	return chapter, nil
}

// GetCustomMangaChapters gets the chapters of a custom manga by applying its selectors to every element
// of the page's chapter list, newest first. The name selector's GetFirst tells the list order: if it's true,
// the page lists the newest chapter first. Elements whose name doesn't match the selector's regex, like an
// illustration released between chapters, are named by their whole text, see chapterNames.
func GetCustomMangaChapters(s CustomMangaScraping) ([]*Chapter, error) {
	contextError := fmt.Sprintf("error getting custom manga chapters from source with %s", s)

	if s.NameSelector == nil {
		return nil, util.AddErrorContext(contextError, errChaptersListNeedsNameSelector)
	}
	page, err := getCustomMangaPage(s)
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	chapters, err := chaptersFromPage(page, s.URL, s.NameSelector, s.URLSelector)
	if err != nil {
		return nil, util.AddErrorContext(contextError, err)
	}

	return chapters, nil
}

// TestCustomMangaSelectors gets the last released chapter and the chapters list of a custom manga, fetching the page once.
// The last released chapter can be found even when the chapters list can't, so the list error is returned in chaptersErr.
func TestCustomMangaSelectors(s CustomMangaScraping) (chapter *Chapter, chapters []*Chapter, chaptersErr error, err error) {
	contextError := fmt.Sprintf("error testing custom manga selectors with %s", s)

	if s.NameSelector == nil && s.URLSelector == nil {
		return nil, nil, nil, util.AddErrorContext(contextError, fmt.Errorf("both manga last released chapter selectors are nil"))
	}
	page, err := getCustomMangaPage(s)
	if err != nil {
		return nil, nil, nil, util.AddErrorContext(contextError, err)
	}

	chapter, err = lastReleasedChapterFromPage(page, s.URL, s.NameSelector, s.URLSelector)
	if err != nil {
		return nil, nil, nil, util.AddErrorContext(contextError, err)
	}
	if s.NameSelector == nil {
		return chapter, nil, errChaptersListNeedsNameSelector, nil
	}
	chapters, chaptersErr = chaptersFromPage(page, s.URL, s.NameSelector, s.URLSelector)

	return chapter, chapters, chaptersErr, nil
}

var errChaptersListNeedsNameSelector = &errordefs.UserError{Message: "The chapters list needs a chapter name selector"}

// getCustomMangaPage checks the selectors and gets the page they're applied to, with a browser if UseBrowser is true,
// or through FlareSolverr if UseFlareSolverr is true.
func getCustomMangaPage(s CustomMangaScraping) (*scrapedPage, error) {
	for _, sel := range []struct {
		selector *HTMLSelector
		field    string
	}{{s.NameSelector, chapterNameField}, {s.URLSelector, chapterURLField}} {
		if sel.selector == nil {
			continue
		}
		if err := selectorPrefixError(sel.selector, sel.field); err != nil {
			return nil, err
		}
	}

	pageURL := s.PageURL()
	if pageURL == "" {
		return nil, errNoPageToScrape
	}
	if s.UseBrowser && s.UseFlareSolverr {
		return nil, errBrowserAndFlareSolverr
	}
	if s.UseBrowser {
		return getPageUsingBrowser(pageURL, s.NameSelector, s.URLSelector)
	}
	if s.UseFlareSolverr {
		return getPageUsingFlareSolverr(pageURL)
	}
	return getPageUsingHTTPRequest(pageURL)
}

var errBrowserAndFlareSolverr = &errordefs.UserError{Message: "Use Browser and Use FlareSolverr can't be used together"}

var errNoPageToScrape = &errordefs.UserError{Message: "Provide the manga URL or the check URL to use the chapter selectors"}

// lastReleasedChapterFromPage applies the selectors to the page to get the last released chapter.
// A chapter found only by its name gets a placeholder URL.
func lastReleasedChapterFromPage(page *scrapedPage, mangaURL string, nameSelector, URLSelector *HTMLSelector) (*Chapter, error) {
	chapter, err := chapterFromPage(page, nameSelector, URLSelector)
	if err != nil {
		return nil, err
	}
	if chapter.URL == "" {
		chapter.URL = customMangaChapterPlaceholderURL(mangaURL, chapter.Chapter)
	}

	return chapter, nil
}

// chaptersFromPage applies the selectors to every element of the page's chapter list.
// The name and URL selectors must match the same number of elements, so the nth URL is the nth chapter's.
func chaptersFromPage(page *scrapedPage, mangaURL string, nameSelector, URLSelector *HTMLSelector) ([]*Chapter, error) {
	selections, err := page.selectAll(nameSelector, chapterNameField)
	if err != nil {
		return nil, err
	}
	if len(selections) == 0 {
		return nil, &errordefs.UserError{Message: fmt.Sprintf("%s selector didn't match any element on the page", chapterNameField)}
	}
	var URLs []string
	if URLSelector != nil {
		URLs, err = page.selectAll(URLSelector, chapterURLField)
		if err != nil {
			return nil, err
		}
		if len(URLs) != len(selections) {
			return nil, &errordefs.UserError{Message: fmt.Sprintf("%s selector matched %d elements and %s selector matched %d, so the chapters list can't tell which URL is of which chapter", chapterNameField, len(selections), chapterURLField, len(URLs))}
		}
		if len(selections) > 1 && URLSelector.GetFirst != nameSelector.GetFirst {
			return nil, &errordefs.UserError{Message: fmt.Sprintf("%s and %s selectors match the chapters list, so Newest Chapter Is First must be the same in both", chapterNameField, chapterURLField)}
		}
	}

	names, err := chapterNames(selections, nameSelector)
	if err != nil {
		return nil, err
	}
	chapters := []*Chapter{}
	for i, chapterName := range names {
		if chapterName == "" {
			continue
		}
		chapter := &Chapter{
			Chapter: chapterName,
			Name:    "Chapter " + chapterName,
			Type:    1,
		}
		if URLSelector != nil {
			chapterURL, err := processSelection(URLs[i], true, URLSelector, chapterURLField)
			if err != nil {
				return nil, err
			}
			chapter.URL, err = page.resolveURL(chapterURL)
			if err != nil {
				return nil, err
			}
		} else {
			chapter.URL = customMangaChapterPlaceholderURL(mangaURL, chapter.Chapter)
		}
		chapters = append(chapters, chapter)
	}
	if !nameSelector.GetFirst {
		slices.Reverse(chapters)
	}

	return chapters, nil
}

// maxExtraChapterNameSize is how much of an extra entry's text is used as its chapter.
// It has to fit the DB column, a varchar(255).
const maxExtraChapterNameSize = 200

// chapterNames returns the chapter of each text got by the name selector, in the same order.
// When the regex works for at least one of them, a text it doesn't work for is an extra entry,
// like an illustration, so its whole text is the chapter. When it works for none, the regex is
// wrong or the site changed, so the error of the first text is returned.
// Empty texts have an empty chapter.
func chapterNames(selections []string, selector *HTMLSelector) ([]string, error) {
	names := make([]string, len(selections))
	var firstErr error
	matched := false
	for i, selection := range selections {
		name, err := processSelection(selection, true, selector, chapterNameField)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			names[i] = truncateText(selection, maxExtraChapterNameSize)
			continue
		}
		matched = true
		names[i] = name
	}
	if !matched {
		return nil, firstErr
	}

	return names, nil
}

// lastReleasedChapterName applies the name selector to the page to get the last released chapter's name.
// It's the same name chapterNames gives to the newest entry.
func (p *scrapedPage) lastReleasedChapterName(selector *HTMLSelector) (string, error) {
	name, err := p.selectValue(selector, chapterNameField)
	if err == nil {
		return name, nil
	}
	selections, selectErr := p.selectAll(selector, chapterNameField)
	if selectErr != nil || len(selections) == 0 {
		return "", err
	}
	names, namesErr := chapterNames(selections, selector)
	if namesErr != nil {
		return "", err
	}
	name = names[len(names)-1]
	if selector.GetFirst {
		name = names[0]
	}
	if name == "" {
		return "", err
	}

	return name, nil
}

// customMangaChapterPlaceholderURL returns the URL of a chapter found only by its name.
// Chapters are identified by their URL in the DB, so it can't be empty. It's the same for
// the same manga page and chapter, so scraping the page again doesn't look like a new chapter.
func customMangaChapterPlaceholderURL(mangaURL, chapter string) string {
	hash := sha256.Sum256([]byte(mangaURL))
	return fmt.Sprintf("%s/%s/%s", CustomMangaURLPrefix, hex.EncodeToString(hash[:8]), url.PathEscape(chapter))
}

// chapterFromPage applies the selectors to the page to get the last released chapter.
func chapterFromPage(page *scrapedPage, nameSelector, URLSelector *HTMLSelector) (*Chapter, error) {
	chapter := &Chapter{
		UpdatedAt: time.Now().Local().Truncate(time.Second),
		Type:      1,
	}
	if nameSelector != nil {
		chapterName, err := page.lastReleasedChapterName(nameSelector)
		if err != nil {
			return nil, err
		}
		chapter.Chapter = chapterName
		chapter.Name = "Chapter " + chapterName
	}
	if URLSelector != nil {
		chapterURL, err := page.selectValue(URLSelector, chapterURLField)
		if err != nil {
			return nil, err
		}
		chapter.URL, err = page.resolveURL(chapterURL)
		if err != nil {
			return nil, err
		}
		if chapter.Chapter == "" {
			chapter.Chapter = UnknownChapter
			chapter.Name = "Chapter " + UnknownChapter
		}
	}

	return chapter, nil
}

var (
	// timeout is the timeout to get the page using an HTTP request, and to wait for each selector's element using the browser.
	timeout = time.Second * 15
	// browserTimeout is the timeout of the whole page scraping using the browser.
	browserTimeout = time.Second * 60
)

// Limits of the responses loaded by the browser, see getPageUsingBrowser.
const (
	maxBrowserResponseBytes = 20 << 20
	maxBrowserPageBytes     = 100 << 20
)

// Names of the custom manga fields scraped by a selector, used in the messages shown to the user.
const (
	chapterNameField = "Chapter name"
	chapterURLField  = "Chapter URL"
)

// scrapedPage is a page fetched once to apply all custom manga selectors to it.
type scrapedPage struct {
	// url is the page final URL, after redirects.
	url         *url.URL
	body        []byte
	contentType string
}

// isXML tells if the page is an XML document instead of an HTML page, the same way colly does.
func (p *scrapedPage) isXML() bool {
	contentType := strings.ToLower(p.contentType)
	if strings.Contains(contentType, "html") {
		return false
	}
	path := strings.ToLower(p.url.Path)
	return strings.Contains(contentType, "xml") || strings.HasSuffix(path, ".xml") || strings.HasSuffix(path, ".xml.gz")
}

// selectValue applies a selector to the page and returns the selected value.
// If more than one element matches the selector, the last is used, or the first if selector.GetFirst is true.
func (p *scrapedPage) selectValue(selector *HTMLSelector, field string) (string, error) {
	selections, err := p.selectAll(selector, field)
	if err != nil {
		return "", err
	}

	var selection string
	if len(selections) > 0 {
		selection = selections[len(selections)-1]
		if selector.GetFirst {
			selection = selections[0]
		}
	}

	return processSelection(selection, len(selections) > 0, selector, field)
}

// selectAll applies a selector to the page and returns the attribute or text of every
// element it matches, in the page order. The values are returned as found, without the regex.
func (p *scrapedPage) selectAll(selector *HTMLSelector, field string) ([]string, error) {
	if err := selectorPrefixError(selector, field); err != nil {
		return nil, err
	}

	selections := []string{}
	if after, ok := strings.CutPrefix(selector.Selector, "css:"); ok {
		doc, err := goquery.NewDocumentFromReader(bytes.NewReader(p.body))
		if err != nil {
			return nil, util.AddErrorContext("error parsing page HTML", err)
		}
		doc.Find(after).Each(func(_ int, s *goquery.Selection) {
			if selector.Attribute != "" {
				selections = append(selections, s.AttrOr(selector.Attribute, ""))
			} else {
				selections = append(selections, s.Text())
			}
		})
		return selections, nil
	}

	after := strings.TrimPrefix(selector.Selector, "xpath:")
	if p.isXML() {
		doc, err := xmlquery.Parse(bytes.NewReader(p.body))
		if err != nil {
			return nil, util.AddErrorContext("error parsing page XML", err)
		}
		nodes, err := xmlquery.QueryAll(doc, after)
		if err != nil {
			return nil, &errordefs.UserError{Message: fmt.Sprintf("%s selector is not a valid XPath: %s", field, err)}
		}
		for _, node := range nodes {
			if selector.Attribute != "" {
				selections = append(selections, node.SelectAttr(selector.Attribute))
			} else {
				selections = append(selections, node.InnerText())
			}
		}
		return selections, nil
	}

	doc, err := htmlquery.Parse(bytes.NewReader(p.body))
	if err != nil {
		return nil, util.AddErrorContext("error parsing page HTML", err)
	}
	nodes, err := htmlquery.QueryAll(doc, after)
	if err != nil {
		return nil, &errordefs.UserError{Message: fmt.Sprintf("%s selector is not a valid XPath: %s", field, err)}
	}
	for _, node := range nodes {
		if selector.Attribute != "" {
			selections = append(selections, htmlquery.SelectAttr(node, selector.Attribute))
		} else {
			selections = append(selections, htmlquery.InnerText(node))
		}
	}
	return selections, nil
}

// resolveURL resolves a chapter URL found in the page, which can be relative, into an absolute URL.
// Relative URLs are resolved against the page's <base> element, if any, else against the page URL.
func (p *scrapedPage) resolveURL(rawURL string) (string, error) {
	ref, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", &errordefs.UserError{Message: fmt.Sprintf("%s selector returned an invalid URL: %s", chapterURLField, rawURL), Err: err}
	}

	base := p.url
	if !p.isXML() {
		if doc, err := htmlquery.Parse(bytes.NewReader(p.body)); err == nil {
			if baseElement := htmlquery.FindOne(doc, "//base[@href]"); baseElement != nil {
				if baseURL, err := p.url.Parse(htmlquery.SelectAttr(baseElement, "href")); err == nil {
					base = baseURL
				}
			}
		}
	}

	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", &errordefs.UserError{Message: fmt.Sprintf("%s selector returned \"%s\", which isn't an http(s) URL", chapterURLField, rawURL)}
	}

	return resolved.String(), nil
}

// selectorPrefixError returns the error for a selector that doesn't start with 'css:' or 'xpath:', or is empty after it.
func selectorPrefixError(selector *HTMLSelector, field string) error {
	if selector.Selector == "" {
		return &errordefs.UserError{Message: fmt.Sprintf("%s selector is empty", field)}
	}
	for _, prefix := range []string{"css:", "xpath:"} {
		if after, ok := strings.CutPrefix(selector.Selector, prefix); ok && strings.TrimSpace(after) == "" {
			return &errordefs.UserError{Message: fmt.Sprintf("%s selector is empty after '%s'", field, prefix)}
		}
	}
	if !strings.HasPrefix(selector.Selector, "css:") && !strings.HasPrefix(selector.Selector, "xpath:") {
		return &errordefs.UserError{Message: fmt.Sprintf("%s selector must start with 'css:' or 'xpath:'", field)}
	}

	return nil
}

// truncateText collapses the text whitespace and cuts it to size runes, for messages.
func truncateText(text string, size int) string {
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > size {
		return string(runes[:size]) + "..."
	}
	return text
}

// processSelection validates what a selector extracted from the page and applies the selector's regex to it.
// matched tells if the selector matched at least one element in the page.
func processSelection(selection string, matched bool, selector *HTMLSelector, field string) (string, error) {
	if !matched {
		return "", &errordefs.UserError{Message: fmt.Sprintf("%s selector didn't match any element on the page", field)}
	}
	if strings.TrimSpace(selection) == "" {
		if selector.Attribute != "" {
			return "", &errordefs.UserError{Message: fmt.Sprintf("%s selector matched, but the element has no '%s' attribute", field, selector.Attribute)}
		}
		return "", &errordefs.UserError{Message: fmt.Sprintf("%s selector matched, but the element's text is empty", field)}
	}

	if selector.Regex != "" {
		re, err := regexp.Compile(selector.Regex)
		if err != nil {
			return "", &errordefs.UserError{Message: fmt.Sprintf("%s regex is invalid: %s", field, err)}
		}
		if re.NumSubexp() == 0 {
			return "", &errordefs.UserError{Message: fmt.Sprintf(`%s regex has no capture group: wrap the chapter in ( ), e.g. Chapter (\d+)`, field)}
		}
		matches := re.FindStringSubmatchIndex(selection)
		if matches == nil {
			return "", &errordefs.UserError{Message: fmt.Sprintf("%s regex didn't match the text \"%s\"", field, truncateText(selection, 80))}
		}
		// The text of the capture groups that matched, in order and separated by a space. Only
		// one matches in an alternation like "Ch\.(\d+)|Chapter (\d+)", and more than one gets
		// the parts of a chapter, like "4 8" from "CHAPTER4 [BLIND JUSTICE] 8". A group inside
		// another one, like in "(\d+(\.\d+)?)", is already part of it, so it's skipped.
		parts := []string{}
		outerEnd := -1
		for group := 1; group <= re.NumSubexp(); group++ {
			groupStart, groupEnd := matches[2*group], matches[2*group+1]
			if groupStart < 0 || groupStart < outerEnd {
				continue
			}
			outerEnd = groupEnd
			if part := strings.TrimSpace(selection[groupStart:groupEnd]); part != "" {
				parts = append(parts, part)
			}
		}
		matched := selection[matches[0]:matches[1]]
		selection = strings.Join(parts, " ")
		if selection == "" {
			return "", &errordefs.UserError{Message: fmt.Sprintf("%s regex matched \"%s\", but its groups are empty", field, truncateText(matched, 80))}
		}
	}

	return strings.TrimSpace(selection), nil
}

// getPageUsingHTTPRequest gets the page with a single HTTP GET request.
func getPageUsingHTTPRequest(pageURL string) (*scrapedPage, error) {
	return getPageUsingTransport(pageURL, util.SafeTransport, timeout)
}

// getPageUsingFlareSolverr gets the page through FlareSolverr, which solves Cloudflare's challenges.
func getPageUsingFlareSolverr(pageURL string) (*scrapedPage, error) {
	if !flaresolverr.Enabled() {
		return nil, util.AddErrorContext(fmt.Sprintf("error getting page '%s' using FlareSolverr", pageURL), flaresolverr.ErrNotConfigured)
	}
	// The collector timeout covers the whole request to FlareSolverr, so it's longer than FlareSolverr's.
	return getPageUsingTransport(pageURL, flaresolverr.Transport(flaresolverr.DefaultTimeout), flaresolverr.DefaultTimeout+timeout)
}

// getPageUsingTransport gets the page with a single HTTP GET request made by transport.
func getPageUsingTransport(pageURL string, transport http.RoundTripper, timeout time.Duration) (*scrapedPage, error) {
	contextError := "error getting page '%s'"

	c := colly.NewCollector(colly.UserAgent(util.DefaultUserAgent))
	c.WithTransport(transport)
	c.SetRequestTimeout(timeout)

	var page *scrapedPage
	c.OnResponse(func(r *colly.Response) {
		page = &scrapedPage{
			url:         r.Request.URL,
			body:        r.Body,
			contentType: r.Headers.Get("Content-Type"),
		}
	})

	err := c.Visit(pageURL)
	if err != nil {
		var userErr *errordefs.UserError
		if errors.As(err, &userErr) {
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), err)
		}
		reason := err.Error()
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			reason = fmt.Sprintf("timeout after %s", timeout)
		}
		visitError := &errordefs.UserError{Message: fmt.Sprintf("Couldn't open the manga URL: %s", reason)}
		if reason != err.Error() {
			visitError.Err = err
		}
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), util.AddErrorContext("error while visiting manga URL", visitError))
	}
	if page == nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), fmt.Errorf("no response received"))
	}

	return page, nil
}

// browserUserAgent returns the browser's own User-Agent without the "Headless" mark that
// sites block. It isn't DefaultUserAgent because a Chromium claiming to be Firefox is easy to detect.
func browserUserAgent(browser *rod.Browser) string {
	version, err := proto.BrowserGetVersion{}.Call(browser)
	if err != nil || version.UserAgent == "" {
		return util.DefaultUserAgent
	}

	return strings.ReplaceAll(version.UserAgent, "HeadlessChrome/", "Chrome/")
}

// getPageUsingBrowser gets the page using a headless browser, so content loaded by JavaScript is included.
// It waits for the selectors' elements to exist in the page before getting the page HTML.
func getPageUsingBrowser(pageURL string, nameSelector, URLSelector *HTMLSelector) (*scrapedPage, error) {
	contextError := "error getting page '%s' using browser"

	ctx, cancel := context.WithTimeout(context.Background(), browserTimeout)
	defer cancel()

	if err := util.CheckPublicURL(ctx, pageURL); err != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), err)
	}

	startBrowserError := &errordefs.UserError{Message: `Couldn't start the browser used by "Use Browser"`}
	var u string
	var err error
	if config.GlobalConfigs.API.RodBrowserPath != "" {
		u, err = launcher.New().Bin(config.GlobalConfigs.API.RodBrowserPath).Headless(true).NoSandbox(true).Set("disable-dev-shm-usage").Set("disable-gpu").Launch()
		if err != nil {
			startBrowserError.Err = util.AddErrorContext("error launching browser", err)
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), startBrowserError)
		}
	}

	browser := rod.New().ControlURL(u).Context(ctx)
	err = browser.Connect()
	if err != nil {
		startBrowserError.Err = util.AddErrorContext("error connecting to browser", err)
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), startBrowserError)
	}
	defer browser.Close()

	timeoutError := &errordefs.UserError{Message: fmt.Sprintf("Couldn't open the manga URL: timeout after %s (browser)", browserTimeout)}

	page, err := browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), util.AddErrorContext("error creating browser page", err))
	}
	defer page.Close()
	err = page.SetUserAgent(&proto.NetworkSetUserAgentOverride{UserAgent: browserUserAgent(browser)})
	if err != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), util.AddErrorContext("error setting user agent", err))
	}

	// Every request the browser makes goes through the API's safe HTTP client, so the
	// page (or a redirect, or a script in it) can't make the browser reach a private address.
	// It's also how the browser's requests to the domains in PROXY_DOMAINS go through the proxy.
	var blockedMutex sync.Mutex
	var blockedDocumentErr error
	blockedError := func() error {
		blockedMutex.Lock()
		defer blockedMutex.Unlock()
		return blockedDocumentErr
	}
	if !util.AllowPrivateURLs() || util.ProxyEnabled() {
		client := &http.Client{
			Transport: util.SafeTransport,
			Timeout:   timeout,
			// Redirects go back to the browser, so it knows the page final URL and the new request is also checked
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		// The responses are loaded in the API process instead of in Chromium, so their size is limited
		var loadedBytes atomic.Int64
		loadResponse := func(h *rod.Hijack) error {
			res, err := client.Do(h.Request.Req())
			if err != nil {
				return err
			}
			defer res.Body.Close()

			body, err := io.ReadAll(io.LimitReader(res.Body, maxBrowserResponseBytes+1))
			if err != nil {
				return err
			}
			if len(body) > maxBrowserResponseBytes {
				return fmt.Errorf("response of '%s' is larger than %d bytes", h.Request.URL(), maxBrowserResponseBytes)
			}
			if loadedBytes.Add(int64(len(body))) > maxBrowserPageBytes {
				return fmt.Errorf("the page responses are larger than %d bytes", maxBrowserPageBytes)
			}

			h.Response.Payload().ResponseCode = res.StatusCode
			for key, values := range res.Header {
				for _, value := range values {
					h.Response.SetHeader(key, value)
				}
			}
			h.Response.Payload().Body = body
			return nil
		}

		router := page.HijackRequests()
		err = router.Add("*", "", func(h *rod.Hijack) {
			if err := loadResponse(h); err != nil {
				var userErr *errordefs.UserError
				if errors.As(err, &userErr) && h.Request.Type() == proto.NetworkResourceTypeDocument {
					blockedMutex.Lock()
					if blockedDocumentErr == nil {
						blockedDocumentErr = userErr
					}
					blockedMutex.Unlock()
				}
				h.Response.Fail(proto.NetworkErrorReasonBlockedByClient)
			}
		})
		if err != nil {
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), util.AddErrorContext("error hijacking browser requests", err))
		}
		go router.Run()
		defer router.Stop()
	}

	err = page.Navigate(pageURL)
	if blockedErr := blockedError(); blockedErr != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), blockedErr)
	}
	if err != nil {
		if ctx.Err() != nil {
			timeoutError.Err = err
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), timeoutError)
		}
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), &errordefs.UserError{Message: fmt.Sprintf("Couldn't open the manga URL: %s", err)})
	}
	err = page.WaitLoad()
	if blockedErr := blockedError(); blockedErr != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), blockedErr)
	}
	if err != nil {
		timeoutError.Err = util.AddErrorContext("error waiting for page to load", err)
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), timeoutError)
	}

	for _, s := range []struct {
		selector *HTMLSelector
		field    string
	}{{nameSelector, chapterNameField}, {URLSelector, chapterURLField}} {
		selector, field := s.selector, s.field
		if selector == nil {
			continue
		}
		if after, ok := strings.CutPrefix(selector.Selector, "css:"); ok {
			_, err = page.Timeout(timeout).Element(after)
		} else {
			_, err = page.Timeout(timeout).ElementX(strings.TrimPrefix(selector.Selector, "xpath:"))
		}
		if blockedErr := blockedError(); blockedErr != nil {
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), blockedErr)
		}
		if err != nil {
			notFoundError := &errordefs.UserError{Message: fmt.Sprintf("%s selector: element not found within %s (browser)", field, timeout), Err: err}
			return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), notFoundError)
		}
	}

	html, err := page.HTML()
	if err != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), util.AddErrorContext("error getting page HTML", err))
	}
	finalURL, err := url.Parse(pageURL)
	if err != nil {
		return nil, util.AddErrorContext(fmt.Sprintf(contextError, pageURL), err)
	}
	if info, err := page.Info(); err == nil {
		if u, err := url.Parse(info.URL); err == nil {
			finalURL = u
		}
	}

	return &scrapedPage{
		url:         finalURL,
		body:        []byte(html),
		contentType: "text/html",
	}, nil
}
