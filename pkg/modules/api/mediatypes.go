package api

import (
	"fmt"
	"mime"
)

// mediaTypes are the types of the files Gotenberg answers with or embeds in a
// PDF that the Go standard library doesn't know. It reads them from the system,
// where they come with the packages of Chromium: without this table, an image
// without them answers another Content-Type and embeds a file as
// application/octet-stream.
var mediaTypes = map[string]string{
	".7z":       "application/x-7z-compressed",
	".bmp":      "image/bmp",
	".csv":      "text/csv",
	".doc":      "application/msword",
	".docx":     "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".dwg":      "image/vnd.dwg",
	".dxf":      "image/vnd.dxf",
	".eml":      "message/rfc822",
	".epub":     "application/epub+zip",
	".gz":       "application/gzip",
	".heic":     "image/heif",
	".ics":      "text/calendar",
	".jp2":      "image/jp2",
	".log":      "text/x-log",
	".markdown": "text/markdown",
	".md":       "text/markdown",
	".mml":      "application/mathml+xml",
	".mp3":      "audio/mpeg",
	".mp4":      "video/mp4",
	".odp":      "application/vnd.oasis.opendocument.presentation",
	".ods":      "application/vnd.oasis.opendocument.spreadsheet",
	".odt":      "application/vnd.oasis.opendocument.text",
	".ppt":      "application/vnd.ms-powerpoint",
	".pptx":     "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".rtf":      "application/rtf",
	".tar":      "application/x-tar",
	".tif":      "image/tiff",
	".tiff":     "image/tiff",
	".tsv":      "text/tab-separated-values",
	".txt":      "text/plain",
	".vcf":      "text/vcard",
	".wav":      "audio/vnd.wave",
	".xhtml":    "application/xhtml+xml",
	".xls":      "application/vnd.ms-excel",
	".xlsx":     "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".xsd":      "application/xml",
	".xsl":      "application/xslt+xml",
	".yaml":     "application/yaml",
	".yml":      "application/yaml",
	".zip":      "application/zip",
}

// registerMediaTypes adds the [mediaTypes] the system doesn't define.
func registerMediaTypes() error {
	for ext, mediaType := range mediaTypes {
		if mime.TypeByExtension(ext) != "" {
			continue
		}

		err := mime.AddExtensionType(ext, mediaType)
		if err != nil {
			return fmt.Errorf("add the media type of %q: %w", ext, err)
		}
	}

	return nil
}
