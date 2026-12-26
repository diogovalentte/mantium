--------------------------------------
-- @name    RawKuma
-- @url     https://rawkuma.net
-- @author  diogovalentte
-- @license MIT
--------------------------------------

----- IMPORTS -----
Html = require("html")
Http = require("http")
HttpUtil = require("http_util")
--- END IMPORTS ---

----- VARIABLES -----
Debug = false
Client = Http.client({ timeout = 20, insecure_ssl = true, debug = Debug })
Base = "https://rawkuma.net"
-- The site blocks requests without a browser user agent
UserAgent = "Mozilla/5.0 (X11; Linux x86_64; rv:158.0) Gecko/20100101 Firefox/158.0"
--- END VARIABLES ---

----- MAIN -----

--- Searches for manga with given query.
-- @param query Query to search for
-- @return Table of tables with the following fields: name, url
function SearchManga(query)
    local doc = getPage(Base .. "/library?sort=popular&q=" .. HttpUtil.query_escape(query))

    local mangas = {}

    -- Each result has links to the manga, one of them with its name, and to its last chapters
    doc:find("article a[href^='/series/']"):each(function(_, el)
        local name = trim(el:text())
        local url = el:attr("href")
        if name ~= "" and url:match("^/series/[^/]+$") and el:find("img"):attr("src") == "" then
            mangas[#mangas + 1] = { url = Base .. url, name = name }
        end
    end)

    return mangas
end

--- Gets the list of all manga chapters.
-- @param mangaURL URL of the manga
-- @return Table of tables with the following fields: name, url

function MangaChapters(mangaURL)
    local doc = getPage(mangaURL)

    local chapters = {}

    doc:find("a[href^='/series/']"):each(function(_, el)
        local url = el:attr("href")
        local number = url:match("^/series/[^/]+/chapter/([^/]+)$")
        if number then
            chapters[#chapters + 1] = { url = Base .. url, name = "Chapter " .. number }
        end
    end)

    reverseTableInPlace(chapters)

    return chapters
end

--- Gets the list of all pages of a chapter.
-- @param chapterURL URL of the chapter
-- @return Table of tables with the following fields: url, index
function ChapterPages(chapterURL)
    local doc = getPage(chapterURL)

    local pages = {}

    doc:find("img.readerPage"):each(function(_, el)
        local url = el:attr("src")
        if not url or url == "" then
            error("could not extract page URL")
        end
        local page = { url = url, index = #pages + 1 }
        pages[#pages + 1] = page
    end)

    if #pages == 0 then
        error("could not extract pages")
    end

    return pages
end

--- END MAIN ---

----- HELPERS -----

--- Gets a page of the site.
-- @param url URL of the page
-- @return Parsed HTML document
function getPage(url)
    local request = Http.request("GET", url)
    request:header_set("User-Agent", UserAgent)
    local result = Client:do_request(request)

    return Html.parse(result.body)
end

function trim(s)
    return (s:gsub("^%s*(.-)%s*$", "%1"))
end

function trimPrefix(s, prefix)
    if s:sub(1, #prefix) == prefix then
        return s:sub(#prefix + 1)
    else
        return s
    end
end

function trimSuffix(s, suffix)
    if s:sub(- #suffix) == suffix then
        return s:sub(1, - #suffix - 1)
    else
        return s
    end
end

function hasPrefix(s, prefix)
    return s:sub(1, #prefix) == prefix
end

function reverseTableInPlace(tbl)
    local left, right = 1, #tbl
    while left < right do
        tbl[left], tbl[right] = tbl[right], tbl[left]
        left = left + 1
        right = right - 1
    end
end

--- END HELPERS ---

-- ex: ts=4 sw=4 et filetype=lua
