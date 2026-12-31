package api

import (
	"fmt"
	"mime"
)

// mediaTypes are the types of the files Gotenberg answers with or embeds in a
// PDF that the Go standard library doesn't know. It would read them from the
// system's MIME database, which no Gotenberg image installs: without this
// table, Gotenberg answers another Content-Type and embeds a file as
// application/octet-stream.
var mediaTypes = map[string]string{
	".7z":       "application/x-7z-compressed",
	".aac":      "audio/aac",
	".aiff":     "audio/x-aiff",
	".avi":      "video/vnd.avi",
	".bmp":      "image/bmp",
	".bz2":      "application/x-bzip2",
	".cer":      "application/pkix-cert",
	".crl":      "application/pkix-crl",
	".csv":      "text/csv",
	".doc":      "application/msword",
	".docm":     "application/vnd.ms-word.document.macroEnabled.12",
	".docx":     "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".dotm":     "application/vnd.ms-word.template.macroEnabled.12",
	".dotx":     "application/vnd.openxmlformats-officedocument.wordprocessingml.template",
	".dwg":      "image/vnd.dwg",
	".dxf":      "image/vnd.dxf",
	".emf":      "image/emf",
	".eml":      "message/rfc822",
	".epub":     "application/epub+zip",
	".fodg":     "application/vnd.oasis.opendocument.graphics-flat-xml",
	".fodp":     "application/vnd.oasis.opendocument.presentation-flat-xml",
	".fods":     "application/vnd.oasis.opendocument.spreadsheet-flat-xml",
	".fodt":     "application/vnd.oasis.opendocument.text-flat-xml",
	".geojson":  "application/geo+json",
	".gz":       "application/gzip",
	".heic":     "image/heif",
	".heif":     "image/heif",
	".ics":      "text/calendar",
	".jp2":      "image/jp2",
	".jpe":      "image/jpeg",
	".jsonld":   "application/ld+json",
	".jxl":      "image/jxl",
	".key":      "application/vnd.apple.keynote",
	".kml":      "application/vnd.google-earth.kml+xml",
	".kmz":      "application/vnd.google-earth.kmz",
	".log":      "text/x-log",
	".markdown": "text/markdown",
	".md":       "text/markdown",
	".mht":      "application/x-mimearchive",
	".mhtml":    "application/x-mimearchive",
	".mkv":      "video/x-matroska",
	".mml":      "application/mathml+xml",
	".mov":      "video/quicktime",
	".mp3":      "audio/mpeg",
	".mp4":      "video/mp4",
	".mpeg":     "video/mpeg",
	".mpg":      "video/mpeg",
	".numbers":  "application/vnd.apple.numbers",
	".odb":      "application/vnd.oasis.opendocument.database",
	".odc":      "application/vnd.oasis.opendocument.chart",
	".odf":      "application/vnd.oasis.opendocument.formula",
	".odg":      "application/vnd.oasis.opendocument.graphics",
	".odp":      "application/vnd.oasis.opendocument.presentation",
	".ods":      "application/vnd.oasis.opendocument.spreadsheet",
	".odt":      "application/vnd.oasis.opendocument.text",
	".otg":      "application/vnd.oasis.opendocument.graphics-template",
	".otp":      "application/vnd.oasis.opendocument.presentation-template",
	".ots":      "application/vnd.oasis.opendocument.spreadsheet-template",
	".ott":      "application/vnd.oasis.opendocument.text-template",
	".p7b":      "application/x-pkcs7-certificates",
	".p7c":      "application/pkcs7-mime",
	".p7m":      "application/pkcs7-mime",
	".p7s":      "application/pkcs7-signature",
	".pages":    "application/vnd.apple.pages",
	".pem":      "application/x-x509-ca-cert",
	".potm":     "application/vnd.ms-powerpoint.template.macroEnabled.12",
	".potx":     "application/vnd.openxmlformats-officedocument.presentationml.template",
	".pps":      "application/vnd.ms-powerpoint",
	".ppsm":     "application/vnd.ms-powerpoint.slideshow.macroEnabled.12",
	".ppsx":     "application/vnd.openxmlformats-officedocument.presentationml.slideshow",
	".ppt":      "application/vnd.ms-powerpoint",
	".pptm":     "application/vnd.ms-powerpoint.presentation.macroEnabled.12",
	".pptx":     "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".psd":      "image/vnd.adobe.photoshop",
	".rar":      "application/vnd.rar",
	".rtf":      "application/rtf",
	".sig":      "application/pgp-signature",
	".sql":      "application/sql",
	".stl":      "model/stl",
	".tar":      "application/x-tar",
	".tif":      "image/tiff",
	".tiff":     "image/tiff",
	".toml":     "application/toml",
	".tsv":      "text/tab-separated-values",
	".txt":      "text/plain",
	".vcf":      "text/vcard",
	".vsd":      "application/vnd.visio",
	".vsdx":     "application/vnd.ms-visio.drawing.main+xml",
	".wav":      "audio/vnd.wave",
	".wmf":      "image/wmf",
	".wmv":      "video/x-ms-wmv",
	".xhtml":    "application/xhtml+xml",
	".xls":      "application/vnd.ms-excel",
	".xlsb":     "application/vnd.ms-excel.sheet.binary.macroEnabled.12",
	".xlsm":     "application/vnd.ms-excel.sheet.macroEnabled.12",
	".xlsx":     "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".xltm":     "application/vnd.ms-excel.template.macroEnabled.12",
	".xltx":     "application/vnd.openxmlformats-officedocument.spreadsheetml.template",
	".xps":      "application/vnd.ms-xpsdocument",
	".xsd":      "application/xml",
	".xsl":      "application/xslt+xml",
	".xslt":     "application/xslt+xml",
	".xz":       "application/x-xz",
	".yaml":     "application/yaml",
	".yml":      "application/yaml",
	".zip":      "application/zip",
	".zst":      "application/zstd",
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
