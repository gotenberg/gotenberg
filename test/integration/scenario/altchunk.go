package scenario

import (
	"archive/zip"
	"bytes"
	"fmt"
)

// altChunkDOCX returns a DOCX that embeds an HTML part (w:altChunk) linking a
// style sheet, an image and a bullet picture under canaryURL. LibreOffice's
// untrusted-referer block does not stop the bullet picture. Before LibreOffice
// 26.8.4 it does not stop the two others either.
func altChunkDOCX(canaryURL string) ([]byte, error) {
	const (
		relationships  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
		wordprocessing = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	)

	parts := []struct {
		name    string
		content string
	}{
		{
			name: "[Content_Types].xml",
			content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="html" ContentType="text/html"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		},
		{
			name: "_rels/.rels",
			content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + relationships + `/officeDocument" Target="word/document.xml"/></Relationships>`,
		},
		{
			name: "word/document.xml",
			content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="` + wordprocessing + `" xmlns:r="` + relationships + `"><w:body><w:p><w:r><w:t>Before the chunk.</w:t></w:r></w:p><w:altChunk r:id="rId1"/><w:p/></w:body></w:document>`,
		},
		{
			name: "word/_rels/document.xml.rels",
			content: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + relationships + `/aFChunk" Target="chunk.html"/></Relationships>`,
		},
		{
			name:    "word/chunk.html",
			content: fmt.Sprintf(`<html><head><link rel="stylesheet" href="%[1]s/altchunk/style.css"></head><body><p>The chunk.</p><img src="%[1]s/altchunk/img.png" width="50" height="50"><ul src="%[1]s/altchunk/bullet.png"><li>The list.</li></ul></body></html>`, canaryURL),
		},
	}

	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, part := range parts {
		f, err := w.Create(part.name)
		if err != nil {
			return nil, fmt.Errorf("create %q: %w", part.name, err)
		}

		_, err = f.Write([]byte(part.content))
		if err != nil {
			return nil, fmt.Errorf("write %q: %w", part.name, err)
		}
	}

	err := w.Close()
	if err != nil {
		return nil, fmt.Errorf("close zip: %w", err)
	}

	return buf.Bytes(), nil
}
