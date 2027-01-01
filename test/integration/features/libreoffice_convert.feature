@libreoffice
@libreoffice-convert
Feature: /forms/libreoffice/convert

  Scenario: POST /forms/libreoffice/convert (Single Document)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Version" should be "{version}"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  # LibreOffice detects OOXML PowerPoint shows from content and converts them
  # like .pptx; only Gotenberg's extension allow list gated them out.
  # See https://github.com/gotenberg/gotenberg/pull/1626.
  Scenario: POST /forms/libreoffice/convert (PowerPoint Show .ppsx)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/slideshow.ppsx | file   |
      | Gotenberg-Output-Filename | foo                     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)

  Scenario: POST /forms/libreoffice/convert (PowerPoint Show .ppsm)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/slideshow.ppsm | file   |
      | Gotenberg-Output-Filename | foo                     | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)

  # A CSV becomes a single Calc sheet named after the input file, and Calc's
  # default page style prints that sheet name as a centered header. Uploads are
  # stored under a UUID-based filename, so the UUID must not leak into the PDF.
  # See https://github.com/gotenberg/gotenberg/issues/1568.
  Scenario: POST /forms/libreoffice/convert (CSV Without Sheet Name Header)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/sheet.csv | file   |
      | Gotenberg-Output-Filename | foo                | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Alice
      """
    Then the "foo.pdf" PDF should NOT have content matching "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}" at page 1

  Scenario: POST /forms/libreoffice/convert (File Name)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/file-name.fods | file   |
      | Gotenberg-Output-Filename | foo                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Header file-name.fods" at page 1
    Then the "foo.pdf" PDF should have content matching "'file-name.fods'#.Budget" at page 1
    Then the "foo.pdf" PDF should NOT have content matching "[0-9a-f]{8}-[0-9a-f]{4}" at page 1

  Scenario: POST /forms/libreoffice/convert (Folder Of The Document)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-file-fields.fodt | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Full: libreoffice-file-fields.fodt end" at page 1
    Then the "foo.pdf" PDF should have content matching "Folder: +end" at page 1
    Then the "foo.pdf" PDF should have content matching "Name: libreoffice-file-fields.fodt end" at page 1

  Scenario: POST /forms/libreoffice/convert (Tracked Changes Accepted By Default)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/tracked_changes.docx | file   |
      | Gotenberg-Output-Filename | foo                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Inserted text.
      """
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Deleted text.
      """

  Scenario: POST /forms/libreoffice/convert (Show Tracked Changes)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/tracked_changes.docx | file   |
      | showTrackedChanges        | true                          | field  |
      | Gotenberg-Output-Filename | foo                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Deleted text.
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Inserted text.
      """

  Scenario: POST /forms/libreoffice/convert (Missing Fonts)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/missing_font.docx | file |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Warnings" should contain "missing-fonts"
    Then the Gotenberg container should log the following entries:
      | LibreOffice drew these fonts with other fonts, as they are not installed: Gotenberg Missing Font |
      | "filename":"missing_font.docx"                                                                   |

  Scenario: POST /forms/libreoffice/convert (Fail On Missing Fonts)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files              | testdata/missing_font.docx | file  |
      | failOnMissingFonts | true                       | field |
    Then the response status code should be 409
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The document 'missing_font.docx' uses fonts that are not installed: Gotenberg Missing Font. Install them on the server, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.
      """

  Scenario: POST /forms/libreoffice/convert (Fail On Missing Fonts, Fonts Installed)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files              | testdata/page_1.docx | file  |
      | failOnMissingFonts | true                 | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"

  # See https://github.com/gotenberg/gotenberg/issues/1794. LibreOffice converts
  # the files in the order of their names. The first and the last have the same
  # content, in the family the second embeds. The second looks different: it
  # draws with its own font.
  Scenario: POST /forms/libreoffice/convert (Embedded Font)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/libreoffice-embedded-font-1-before.docx | file |
      | files | testdata/libreoffice-embedded-font-2-embeds.docx | file |
      | files | testdata/libreoffice-embedded-font-3-after.docx  | file |
    Then the response status code should be 200
    Then there should be 3 PDF(s) in the response
    Then the "libreoffice-embedded-font-1-before.docx.pdf" and "libreoffice-embedded-font-2-embeds.docx.pdf" PDFs should NOT look the same at page 1
    Then the "libreoffice-embedded-font-1-before.docx.pdf" and "libreoffice-embedded-font-3-after.docx.pdf" PDFs should look the same at page 1

  Scenario: POST /forms/libreoffice/convert (Many Documents)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | files                     | testdata/page_2.docx | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.zip         |
      | page_1.docx.pdf |
      | page_2.docx.pdf |
    Then the "page_1.docx.pdf" PDF should have 1 page(s)
    Then the "page_2.docx.pdf" PDF should have 1 page(s)
    Then the "page_1.docx.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "page_2.docx.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """

  # See:
  # https://github.com/gotenberg/gotenberg/issues/104
  # https://github.com/gotenberg/gotenberg/issues/730
  Scenario: POST /forms/libreoffice/convert (Non-basic Latin Characters)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/Special_Chars_ß.docx | file   |
      | Gotenberg-Output-Filename | foo                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  Scenario: POST /forms/libreoffice/convert (Protected)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/protected_page_1.docx | file |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The document 'protected_page_1.docx' is password-protected. Provide its password in the 'password' form field.
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files    | testdata/protected_page_1.docx | file  |
      | password | foo                            | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # LibreOffice asks for the password of a .doc file by its name alone.
  Scenario: POST /forms/libreoffice/convert (Protected Word 97)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/protected_page_1.doc | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      LibreOffice could not read the document 'protected_page_1.doc'. Ensure the file is not corrupted and that its extension matches its actual format.
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/protected_page_1.doc | file   |
      | password                  | foo                           | field  |
      | Gotenberg-Output-Filename | foo                           | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Page 1" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files    | testdata/protected_page_1.doc | file  |
      | password | bar                           | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The password for the document 'protected_page_1.doc' is incorrect. Check the 'password' form field.
      """

  Scenario: POST /forms/libreoffice/convert (Landscape)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should NOT be set to landscape orientation
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | landscape                 | true                 | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should be set to landscape orientation

  Scenario: POST /forms/libreoffice/convert (Tagged PDF)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should NOT be tagged
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | nativeTaggedPdf           | true                 | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should be tagged

  # LibreOffice writes no /PageLayout for the default, and no /TwoColumnLeft.
  Scenario Outline: POST /forms/libreoffice/convert (Page Layout <pageLayout>)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | pageLayout                | <pageLayout>         | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF <should> have the page layout "<layout>"

    Examples:
      | pageLayout     | should     | layout         |
      | default        | should NOT | SinglePage     |
      | singlePage     | should     | SinglePage     |
      | oneColumn      | should     | OneColumn      |
      | twoColumnRight | should     | TwoColumnRight |

  # LibreOffice exports comments and skips the blank pages Writer inserts unless
  # told otherwise, so false must reach it.
  Scenario Outline: POST /forms/libreoffice/convert (Export Notes <exportNotes>)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-comment.fodt | file   |
      | exportNotes               | <exportNotes>                     | field  |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF <should> have a "Text" annotation at page 1

    Examples:
      | exportNotes | should     |
      | false       | should NOT |
      | true        | should     |

  Scenario Outline: POST /forms/libreoffice/convert (Skip Empty Pages <skipEmptyPages>)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-odd-page.fodt | file   |
      | skipEmptyPages            | <skipEmptyPages>                   | field  |
      | Gotenberg-Output-Filename | foo                                | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have <pages> page(s)

    Examples:
      | skipEmptyPages | pages |
      | false          | 3     |
      | true           | 2     |

  Scenario: POST /forms/libreoffice/convert (Native Page Ranges - Single Document)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.docx | file   |
      | nativePages               | 2-3                   | field  |
      | Gotenberg-Output-Filename | foo                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Page 3
      """

  Scenario: POST /forms/libreoffice/convert (Native Page Ranges - Many Documents)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.docx  | file   |
      | files                     | testdata/pages_12.docx | file   |
      | nativePages               | 2-3                    | field  |
      | Gotenberg-Output-Filename | foo                    | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.zip           |
      | pages_3.docx.pdf  |
      | pages_12.docx.pdf |
    Then the "pages_3.docx.pdf" PDF should have 2 page(s)
    Then the "pages_12.docx.pdf" PDF should have 2 page(s)
    Then the "pages_3.docx.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "pages_3.docx.pdf" PDF should have the following content at page 2:
      """
      Page 3
      """
    Then the "pages_12.docx.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "pages_12.docx.pdf" PDF should have the following content at page 2:
      """
      Page 3
      """

  # A document that sets no page size, such as a CSV, falls back to the image's
  # paper size, A4, and not to the Letter of LibreOfficeKit's en-US locale.
  # See https://github.com/gotenberg/gotenberg/issues/1723.
  Scenario: POST /forms/libreoffice/convert (Paper Size)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/sheet.csv | file   |
      | Gotenberg-Output-Filename | foo                | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 595.3x841.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | paperSize                 | A4                   | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 595.3x841.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | paperSize                 | A5                   | field  |
      | landscape                 | true                 | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 595.3x419.5 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | paperWidth                | 4in                  | field  |
      | paperHeight               | 6in                  | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 288x432 points

  # A named size turns to the orientation of each page, here two portrait pages
  # and a landscape one, unless landscape sets it. A width and a height give the
  # exact page.
  Scenario: POST /forms/libreoffice/convert (Paper Size Keeps The Orientation Of Each Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperSize                 | A3                                   | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 841.9x1190.6 points
    Then the "foo.pdf" PDF page 2 should be 1190.6x841.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperSize                 | A3                                   | field  |
      | landscape                 | false                                | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 841.9x1190.6 points
    Then the "foo.pdf" PDF page 2 should be 841.9x1190.6 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperSize                 | A3                                   | field  |
      | landscape                 | true                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF page 1 should be 1190.6x841.9 points
    Then the "foo.pdf" PDF page 2 should be 1190.6x841.9 points
    Then the "foo.pdf" PDF page 3 should be 1190.6x841.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperWidth                | 297mm                                | field  |
      | paperHeight               | 420mm                                | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 841.9x1190.6 points
    Then the "foo.pdf" PDF page 2 should be 841.9x1190.6 points

  # A slide or a drawing shrinks to fit the paper, centered, and never grows.
  Scenario: POST /forms/libreoffice/convert (Paper Size On A Presentation)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-slides.fodp | file   |
      | paperSize                 | A5                               | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 595.3x419.5 points
    Then the "foo.pdf" PDF page 2 should be 595.3x419.5 points
    Then the "foo.pdf" PDF text "Slide 1" at page 1 should start at 47.9,99.8 points
    Then the "foo.pdf" PDF should have a "Link" annotation at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-slides.fodp | file   |
      | paperSize                 | A4                               | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 841.9x595.3 points
    Then the "foo.pdf" PDF page 2 should be 841.9x595.3 points
    Then the "foo.pdf" PDF text "Slide 1" at page 1 should start at 87.9,151.0 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-slides.fodp | file   |
      | paperSize                 | A5                               | field  |
      | landscape                 | false                            | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 419.5x595.3 points
    Then the "foo.pdf" PDF page 2 should be 419.5x595.3 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-slides.fodp | file   |
      | paperWidth                | 100mm                            | field  |
      | paperHeight               | 100mm                            | field  |
      | nativePdfa                | PDF/A-2b                         | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 283.5x283.5 points
    Then the "foo.pdf" PDF page 2 should be 283.5x283.5 points
    Then the response PDF(s) should be valid "PDF/A-2b" with a tolerance of 0 failed rule(s)
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-slides.fodp | file   |
      | paperSize                 | A5                               | field  |
      | pagesPerExport            | 1                                | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 595.3x419.5 points
    Then the "foo.pdf" PDF page 2 should be 595.3x419.5 points

  Scenario: POST /forms/libreoffice/convert (Only Notes Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-slides.fodp | file   |
      | exportOnlyNotesPages      | true                             | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 595.3x841.9 points
    Then the "foo.pdf" PDF page 2 should be 595.3x841.9 points
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Speaker note 2
      """

  # The second of the four sheets is hidden, and the third one is empty. The
  # first one reads the hidden sheet.
  Scenario: POST /forms/libreoffice/convert (Hidden Sheets)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Budget total 42
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Plan 2026
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | exportHiddenSheets        | true                             | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Rate one 40
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | singlePage                | true                             | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Budget total 42
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Plan 2026
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | singlePage                | true                             | field  |
      | exportHiddenSheets        | true                             | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Rate one 40
      """

  # A sheet the field names prints even when it is hidden. A number counts the
  # hidden sheets.
  Scenario: POST /forms/libreoffice/convert (Sheets)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | sheets                    | ["2026"]                         | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Plan 2026
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | sheets                    | [2,1]                            | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Budget total 42
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Rate one 40
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | sheets                    | ["Rates"]                        | field  |
      | singlePage                | true                             | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Rate one 40
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-sheets.fods | file   |
      | sheets                    | ["Empty"]                        | field  |
      | singlePage                | true                             | field  |
      | Gotenberg-Output-Filename | foo                              | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF page 1 should be 595.3x841.9 points

  # Each slide links to the five slides and to a file, and slide One to a slide
  # that does not exist. Slide Two is hidden. A link to a slide the PDF leaves
  # out leads nowhere: never to the path of the document on the server.
  Scenario: POST /forms/libreoffice/convert (Links Of Left Out Slides)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-slides.odp | file   |
      | nativePages               | 3-4                                    | field  |
      | Gotenberg-Output-Filename | foo                                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "Slide Three" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Slide Four" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF bookmarks should be "Three 1, Four 2"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-slides.odp | file   |
      | nativePages               | 5,1                                    | field  |
      | Gotenberg-Output-Filename | foo                                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "Slide Five" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Slide One" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF bookmarks should be "Five 1, One 2"

  # Sheet Two is hidden and sheet Three is empty.
  Scenario: POST /forms/libreoffice/convert (Links Of Left Out Sheets)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-sheets.fods | file   |
      | singlePage                | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have content matching "Sheet One" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, 3, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Four" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, 3, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Five" at page 3
    Then the "foo.pdf" PDF links at page 3 should lead to "1, 2, 3, file:///srv/report.docx"
    Then the "foo.pdf" PDF bookmarks should be "One 1, Four 2, Five 3"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-sheets.fods | file   |
      | singlePage                | true                                    | field  |
      | exportHiddenSheets        | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 4 page(s)
    Then the "foo.pdf" PDF should have content matching "Sheet One" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Two" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Four" at page 3
    Then the "foo.pdf" PDF links at page 3 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Five" at page 4
    Then the "foo.pdf" PDF links at page 4 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-sheets.fods | file   |
      | singlePage                | true                                    | field  |
      | sheets                    | ["Two","Five"]                          | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "Sheet Two" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Five" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, file:///srv/report.docx"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-sheets.fods | file   |
      | sheets                    | ["One","Two"]                           | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "Sheet One" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Two" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, file:///srv/report.docx"

  # Each document links to files beside and above it, to a file by its absolute
  # path, to a place it has and, but for the DOCX, to one it does not have. A
  # relative link stays relative: it never leads to a folder of the server.
  Scenario: POST /forms/libreoffice/convert (Relative Links)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-relative-links.docx | file   |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF links at page 1 should lead to "1, ../../../shared/plan.docx, ../up.xlsx, file:///srv/report.docx, https://example.com/, other.odt, sub/page.html#part"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-relative-links.fods | file   |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF links at page 1 should lead to "1, ../../../shared/plan.docx, ../up.xlsx, file:///srv/report.docx, https://example.com/, other.odt, sub/page.html#part"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-relative-links.html | file   |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF links at page 1 should lead to "1, ../../../shared/plan.docx, ../up.xlsx, file:///srv/report.docx, https://example.com/, other.odt, sub/page.html#part"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                       | testdata/libreoffice-relative-links.docx | file   |
      | convertOooTargetToPdfTarget | true                                     | field  |
      | nativePdfa                  | PDF/A-2b                                 | field  |
      | Gotenberg-Output-Filename   | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF links at page 1 should lead to "1, ../../../shared/plan.docx, ../up.xlsx, file:///srv/report.docx, https://example.com/, other.pdf, sub/page.html#part"
    Then the response PDF(s) should be valid "PDF/A-2b" with a tolerance of 0 failed rule(s)
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-relative-links.fods | file   |
      | exportLinksRelativeFsys   | true                                     | field  |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF links at page 1 should lead to "1, ../../../shared/plan.docx, ../../../srv/report.docx, ../up.xlsx, https://example.com/, other.odt, sub/page.html#part"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-relative-links.fods | file   |
      | singlePage                | true                                     | field  |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF links at page 1 should lead to "1, ../../../shared/plan.docx, ../up.xlsx, file:///srv/report.docx, https://example.com/, other.odt, sub/page.html#part"

  # The pages are the sheets that print, once the hidden, unselected and empty
  # ones are out.
  Scenario: POST /forms/libreoffice/convert (Native Pages With Single Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-sheets.fods | file   |
      | singlePage                | true                                    | field  |
      | nativePages               | 2-3                                     | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "Sheet Four" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Sheet Five" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, file:///srv/report.docx"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-sheets.fods | file   |
      | singlePage                | true                                    | field  |
      | sheets                    | [1,2,5]                                 | field  |
      | nativePages               | 2                                       | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "Sheet Two" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, file:///srv/report.docx"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files       | testdata/libreoffice-linked-sheets.fods | file  |
      | singlePage  | true                                    | field |
      | nativePages | 4                                       | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      LibreOffice could not apply the pages '4' to the document 'libreoffice-linked-sheets.fods'. Check the 'nativePages' form field; valid values look like '1-4', '2' or '1,3,5-7'.
      """

  Scenario: POST /forms/libreoffice/convert (Sheets Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/libreoffice-sheets.fods | file  |
      | sheets | ["Nope"]                         | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data for the document 'libreoffice-sheets.fods': the workbook has no sheet named "Nope"
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/libreoffice-sheets.fods | file  |
      | sheets | [1,5]                            | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data for the document 'libreoffice-sheets.fods': the workbook has no sheet 5: it has 4
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/libreoffice-sheets.fods | file  |
      | sheets | ["Budget",2]                     | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'sheets' is invalid (got '["Budget",2]', want a JSON array of sheet names, such as ["Budget","2026"], or of sheet numbers from 1, such as [1,3])
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/libreoffice-slides.fodp | file  |
      | files  | testdata/sheet.csv               | file  |
      | sheets | [1]                              | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'sheets' applies to workbooks, such as .xlsx and .ods files, and the request has none
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files              | testdata/page_1.docx | file  |
      | exportHiddenSheets | true                 | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'exportHiddenSheets' applies to workbooks, such as .xlsx and .ods files, and the request has none
      """

  # A margin is the distance from the edge of the page to its content, on every
  # page. The header keeps its own distance from the edge while it fits.
  Scenario: POST /forms/libreoffice/convert (Margins)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | marginTop                 | 40mm                                 | field  |
      | marginRight               | 10mm                                 | field  |
      | marginBottom              | 20mm                                 | field  |
      | marginLeft                | 30mm                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF text "Header" at page 1 should start at 85.0,39.6 points
    Then the "foo.pdf" PDF text "Line 1" at page 1 should start at 85.0,124.6 points
    Then the "foo.pdf" PDF text "Line 49" at page 2 should start at 85.0,124.6 points
    Then the "foo.pdf" PDF text "Landscape section" at page 3 should start at 85.0,124.6 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | marginTop                 | 2                    | field  |
      | marginLeft                | 0.5                  | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF text "Page 1" at page 1 should start at 36.1,154.3 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | marginTop                 | 30mm                                 | field  |
      | marginLeft                | 30mm                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 7 page(s)
    Then the "foo.pdf" PDF text "Wide 1.1" at page 1 should start at 86.0,138.6 points
    Then the "foo.pdf" PDF text "Small 1.1" at page 7 should start at 86.0,138.6 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | marginTop                 | 1in                                 | field  |
      | marginLeft                | 0                                   | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF text "R1C1" at page 1 should start at 1.0,81.7 points

  # The header moves toward the edge to make room, then pushes the content.
  Scenario: POST /forms/libreoffice/convert (Margins Smaller Than The Header)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | marginTop                 | 10mm                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF text "Header" at page 1 should start at 28.4,25.7 points
    Then the "foo.pdf" PDF text "Line 1" at page 1 should start at 28.4,39.6 points
    Then the "foo.pdf" PDF text "Landscape section" at page 3 should start at 71.0,39.6 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | marginTop                 | 0                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF text "Header" at page 1 should start at 28.4,11.2 points
    Then the "foo.pdf" PDF text "Line 1" at page 1 should start at 28.4,25.0 points
    Then the "foo.pdf" PDF text "Landscape section" at page 3 should start at 71.0,11.2 points

  Scenario: POST /forms/libreoffice/convert (Margins With Pages Per Export)
    Given I have a Gotenberg container with the following environment variable(s):
      | LOG_LEVEL | debug |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | marginTop                 | 40mm                                 | field  |
      | marginRight               | 10mm                                 | field  |
      | marginBottom              | 20mm                                 | field  |
      | marginLeft                | 30mm                                 | field  |
      | pagesPerExport            | 1                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF text "Header" at page 1 should start at 85.0,39.6 points
    Then the "foo.pdf" PDF text "Line 1" at page 1 should start at 85.0,124.6 points
    Then the "foo.pdf" PDF text "Line 49" at page 2 should start at 85.0,124.6 points
    Then the "foo.pdf" PDF text "Landscape section" at page 3 should start at 85.0,124.6 points
    Then the Gotenberg container should log the following entries:
      | export the document in 3 parts |

  # The first sheet takes 3 pages across and 2 down, the second one page. A fit
  # shrinks a sheet and never enlarges it.
  Scenario: POST /forms/libreoffice/convert (Fit To Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 7 page(s)
    Then the "foo.pdf" PDF text "Small 1.1" at page 7 should start at 29.4,81.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | fitToPagesWide            | 1                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF text "Small 1.1" at page 2 should start at 29.4,81.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | fitToPagesTall            | 1                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF text "Small 1.1" at page 3 should start at 29.4,81.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | fitToPagesWide            | 2                                    | field  |
      | fitToPagesTall            | 2                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 5 page(s)
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | fitToPagesWide            | 1                                    | field  |
      | fitToPagesTall            | 1                                    | field  |
      | marginLeft                | 50mm                                 | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF text "Small 1.1" at page 2 should start at 142.7,81.9 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | fitToPagesWide            | 1                                   | field  |
      | fitToPagesTall            | 1                                   | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)

  # A presentation has no margins and no fit: the fields leave it as it is.
  Scenario: POST /forms/libreoffice/convert (Margins And Fit To Pages On A Presentation)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-hidden-slides.fodp | file   |
      | marginTop                 | 2                                       | field  |
      | marginLeft                | 90                                      | field  |
      | fitToPagesWide            | 1                                       | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 793.7x446.5 points
    Then the "foo.pdf" PDF text "Slide 1" at page 1 should start at 63.8,76.6 points

  # Excel saves a CSV in the code page of Windows. LibreOffice cannot tell most
  # of the other code pages apart: the locale does.
  Scenario: POST /forms/libreoffice/convert (Text Encodings)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-windows-1252.csv | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Prénom" at page 1
    Then the "foo.pdf" PDF should have content matching "Hélène" at page 1
    Then the "foo.pdf" PDF should have content matching "€" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-windows-1250.txt | file   |
      | locale                    | pl-PL                                 | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Zażółć gęślą jaźń" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-utf-16.tsv | file   |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "Prénom" at page 1
    Then the "foo.pdf" PDF should have content matching "1,50;x" at page 1
    Then the "foo.pdf" PDF should NOT have content matching "[0-9a-f]{8}-[0-9a-f]{4}" at page 1

  Scenario: POST /forms/libreoffice/convert (CSV Separators)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-windows-1252.csv | file   |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "1,50" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-windows-1252.csv | file   |
      | csvSeparators             | ;                                     | field  |
      | Gotenberg-Output-Filename | foo                                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "1,50" at page 1
    Then the "foo.pdf" PDF should NOT have content matching "Prénom;" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-utf-16.tsv | file   |
      | csvSeparators             | \\t;                            | field  |
      | Gotenberg-Output-Filename | foo                             | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "1,50" at page 1
    Then the "foo.pdf" PDF should NOT have content matching "1,50;x" at page 1

  Scenario: POST /forms/libreoffice/convert (CSV Without Types)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-types.csv | file   |
      | Gotenberg-Output-Filename | foo                            | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "00123" at page 1
    Then the "foo.pdf" PDF should NOT have content matching "1234567890123456789" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-types.csv | file   |
      | csvDetectTypes            | false                          | field  |
      | Gotenberg-Output-Filename | foo                            | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "00123" at page 1
    Then the "foo.pdf" PDF should have content matching "1234567890123456789" at page 1
    Then the "foo.pdf" PDF should have content matching "1/2" at page 1
    Then the "foo.pdf" PDF should have content matching "1e5" at page 1
    Then the "foo.pdf" PDF should have content matching "2026-12-25" at page 1

  Scenario: POST /forms/libreoffice/convert (Repeat Rows)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | fitToPagesWide            | 1                                   | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should NOT have content matching "R1C2" at page 2
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | fitToPagesWide            | 1                                   | field  |
      | repeatRows                | 2                                   | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "R1C2" at page 2
    Then the "foo.pdf" PDF should have content matching "R2C2" at page 2
    Then the "foo.pdf" PDF should NOT have content matching "R3C2" at page 2
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | repeatRows                | 1                                    | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 7 page(s)
    Then the "foo.pdf" PDF should have content matching "Wide 1.1" at page 2
    Then the "foo.pdf" PDF should NOT have content matching "Wide 2.1" at page 2
    Then the "foo.pdf" PDF should have content matching "Small 1.1" at page 7

  Scenario: POST /forms/libreoffice/convert (Gridlines And Headings)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | fitToPagesWide            | 1                                   | field  |
      | printGridlines            | true                                | field  |
      | printHeadings             | true                                | field  |
      | marginTop                 | 10mm                                | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "A\s+B\s+C\s+D" at page 1
    Then the "foo.pdf" PDF should have content matching "A\s+B\s+C\s+D" at page 2

  # A workbook can store results that its cells no longer give. A formula
  # LibreOffice cannot compute keeps the one of the workbook.
  Scenario: POST /forms/libreoffice/convert (Recalculate)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-stale-results.xlsx | file   |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "999" at page 1
    Then the "foo.pdf" PDF should have content matching "777" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-stale-results.xlsx | file   |
      | recalculate               | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "999" at page 1
    Then the "foo.pdf" PDF should have content matching "6" at page 1
    Then the "foo.pdf" PDF should have content matching "777" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-full-calculation.xlsx | file   |
      | Gotenberg-Output-Filename | foo                                        | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "999" at page 1
    Then the "foo.pdf" PDF should have content matching "6" at page 1
    Then the "foo.pdf" PDF should have content matching "777" at page 1

  Scenario: POST /forms/libreoffice/convert (Spreadsheet Fields Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files          | testdata/sheet.csv | file  |
      | csvSeparators  | ;"                 | field |
      | repeatRows     | 0                  | field |
      | printGridlines | maybe              | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'csvSeparators' is invalid (got ';"', want characters such as ; or \t, not a double quote nor a line break)
      form field 'repeatRows' is invalid (got '0', want an integer from 1 to 1048576)
      form field 'printGridlines' is invalid (got 'maybe', want true or false)
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/page_1.docx | file  |
      | repeatRows | 1                    | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'repeatRows' applies to spreadsheets, and the request has none
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files         | testdata/table.xlsx | file  |
      | csvSeparators | ;                   | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'csvSeparators' applies to .csv and .tsv files, and the request has none
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/sheet.csv | file  |
      | singlePage | true               | field |
      | repeatRows | 1                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: 'singlePage' prints each sheet on one page: remove it, or remove 'repeatRows'
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files         | testdata/sheet.csv | file  |
      | singlePage    | true               | field |
      | printHeadings | true               | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: 'printHeadings' does not combine with 'singlePage': set it to false, or remove one of them
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/libreoffice-page-setup.csv | file  |
      | repeatRows | 60                                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The rows to repeat leave no room for the others on a page of the document 'libreoffice-page-setup.csv'. Lower the 'repeatRows' form field.
      """

  Scenario: POST /forms/libreoffice/convert (Margins Too Large)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files        | testdata/page_1.docx | file  |
      | marginTop    | 6in                  | field |
      | marginBottom | 6in                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The margins leave no room for the content on a page of the document 'page_1.docx'. Lower the 'marginTop' and 'marginBottom' form fields.
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/libreoffice-page-setup.csv | file  |
      | marginLeft | 30cm                                | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The margins leave no room for the content on a page of the document 'libreoffice-page-setup.csv'. Lower the 'marginLeft' form field.
      """
    # Only the second sheet is too short for these margins: they need no room on
    # a sheet that does not print.
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files        | testdata/libreoffice-page-setup.fods | file  |
      | marginTop    | 110mm                                | field |
      | marginBottom | 110mm                                | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The margins leave no room for the content on a page of the document 'libreoffice-page-setup.fods'. Lower the 'marginTop' and 'marginBottom' form fields.
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | marginTop                 | 110mm                                | field  |
      | marginBottom              | 110mm                                | field  |
      | sheets                    | ["Wide"]                             | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 21 page(s)
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files        | testdata/page_1.docx | file  |
      | paperSize    | A5                   | field |
      | landscape    | true                 | field |
      | marginTop    | 100mm                | field |
      | marginBottom | 60mm                 | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: 'marginTop' and 'marginBottom' leave no room for the content: want less than the height of the page, 5.83in
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | paperSize                 | A5                   | field  |
      | marginTop                 | 100mm                | field  |
      | marginBottom              | 60mm                 | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF text "Page 1" at page 1 should start at 72.1,293.8 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files          | testdata/libreoffice-page-setup.fods | file  |
      | singlePage     | true                                 | field |
      | fitToPagesTall | 1                                    | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: 'singlePage' prints each sheet on one page: remove it, or remove 'fitToPagesWide' and 'fitToPagesTall'
      """

  # The first document LibreOffice converts sets how it compares the names of the
  # preparation macro, and the small letter of I is not i in Turkish.
  Scenario: POST /forms/libreoffice/convert (Turkish First)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/sheet.csv | file  |
      | locale | tr-TR              | field |
    Then the response status code should be 200
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/sheet.csv | file  |
      | locale | en-US              | field |
    Then the response status code should be 200

  # The locale formats Excel's locale-dependent formats, here a short date, a
  # system long date, a number and a currency, and picks the fallback paper
  # size. A conversion without one follows the system locale, whatever an
  # earlier conversion set: LibreOfficeKit keeps the language of a load.
  # See https://github.com/gotenberg/gotenberg/issues/1737.
  Scenario: POST /forms/libreoffice/convert (Locale)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/locale.xlsx | file   |
      | locale                    | de-DE                | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 595.3x841.9 points
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      08.01.2026
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Donnerstag, 8. Januar 2026
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      1.234.567,89 €
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/locale.xlsx | file   |
      | locale                    | en-US                | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 612x792 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/locale.xlsx | file   |
      | locale                    | de-DE                | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/locale.xlsx | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF first page should be 595.3x841.9 points
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      1/8/2026
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Thursday, January 8, 2026
      """
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      $1,234,567.89
      """

  # A field the route does not read answers 400, and a Gotenberg 8 one says what
  # replaced it, a file field included.
  Scenario: POST /forms/libreoffice/convert (Stages Sent As A File)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx | file |
      | stages | testdata/page_1.docx | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' arrived as a file; send it as text, without a filename
      """

  Scenario: POST /forms/libreoffice/convert (Unknown Form Fields)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files        | testdata/page_1.docx | file  |
      | embeds       | testdata/embed_1.xml | file  |
      | landscpae    | true                 | field |
      | pdfa         | PDF/A-1a             | field |
      | merge        | true                 | field |
      | imageQuality | 50                   | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'imageQuality' is unknown to this route; Gotenberg 9 lowers image quality at export: use 'nativeQuality' or 'nativeReduceImageResolution', or add {"op":"optimize","imageQuality":75} to 'stages'
      form field 'landscpae' is unknown to this route; did you mean 'landscape'?
      form field 'merge' is unknown to this route; Gotenberg 9 moved it to a stage: add {"op":"merge"} to 'stages'
      form field 'pdfa' is unknown to this route; Gotenberg 9 renamed it 'nativePdfa', which takes PDF/A-1b, PDF/A-2b, PDF/A-3b or PDF/A-4, or add {"op":"remediate","profile":"PDF/A-1a"} to 'stages'
      form file field 'embeds' is unknown to this route; Gotenberg 9 reads every file from 'files': upload it there, and add {"op":"attach","file":"data.xml"} to 'stages'
      """

  Scenario: POST /forms/libreoffice/convert (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | locale                          | en_AU | field |
      | landscape                       | foo   | field |
      | exportFormFields                | foo   | field |
      | allowDuplicateFieldNames        | foo   | field |
      | nativeBookmarks                 | foo   | field |
      | exportBookmarksToPdfDestination | foo   | field |
      | exportPlaceholders              | foo   | field |
      | exportNotes                     | foo   | field |
      | exportNotesPages                | foo   | field |
      | exportOnlyNotesPages            | foo   | field |
      | exportNotesInMargin             | foo   | field |
      | showTrackedChanges              | foo   | field |
      | failOnMissingFonts              | foo   | field |
      | convertOooTargetToPdfTarget     | foo   | field |
      | exportLinksRelativeFsys         | foo   | field |
      | exportHiddenSlides              | foo   | field |
      | exportHiddenSheets              | foo   | field |
      | skipEmptyPages                  | foo   | field |
      | addOriginalDocumentAsStream     | foo   | field |
      | singlePage                      | foo   | field |
      | nativeTaggedPdf                 | foo   | field |
      | initialView                     | foo   | field |
      | initialPage                     | -1    | field |
      | magnification                   | foo   | field |
      | zoom                            | -1    | field |
      | pageLayout                      | foo   | field |
      | resizeWindowToInitialPage       | foo   | field |
      | centerWindow                    | foo   | field |
      | openInFullScreenMode            | foo   | field |
      | displayPDFDocumentTitle         | foo   | field |
      | hideViewerMenubar               | foo   | field |
      | hideViewerToolbar               | foo   | field |
      | hideViewerWindowControls        | foo   | field |
      | useTransitionEffects            | foo   | field |
      | openBookmarkLevels              | 15    | field |
      | nativeLosslessImageCompression  | foo   | field |
      | nativeQuality                   | -1    | field |
      | nativeReduceImageResolution     | foo   | field |
      | nativeMaxImageResolution        | 10    | field |
      | downscaleImagesTo               | -1    | field |
      | pagesPerExport                  | -1    | field |
      | marginTop                       | -1cm  | field |
      | marginRight                     | foo   | field |
      | marginBottom                    | -1    | field |
      | marginLeft                      | -1pt  | field |
      | fitToPagesWide                  | 0     | field |
      | fitToPagesTall                  | 1.5   | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response header "Gotenberg-Version" should be "{version}"
    Then the response body should match string:
      """
      Invalid form data: no file that this route reads; the request has no file
      form field 'locale' is invalid (got 'en_AU', want a BCP 47 language tag, such as en-AU or de-DE)
      form field 'landscape' is invalid (got 'foo', want true or false)
      form field 'marginTop' is invalid (got '-1cm', want a length of 0 or more)
      form field 'marginRight' is invalid (got 'foo', want a number, optionally followed by pt, px, in, mm, cm or pc)
      form field 'marginBottom' is invalid (got '-1', want a length of 0 or more)
      form field 'marginLeft' is invalid (got '-1pt', want a length of 0 or more)
      form field 'fitToPagesWide' is invalid (got '0', want an integer from 1 to 32767)
      form field 'fitToPagesTall' is invalid (got '1.5', want an integer from 1 to 32767)
      form field 'exportFormFields' is invalid (got 'foo', want true or false)
      form field 'allowDuplicateFieldNames' is invalid (got 'foo', want true or false)
      form field 'nativeBookmarks' is invalid (got 'foo', want true or false)
      form field 'exportBookmarksToPdfDestination' is invalid (got 'foo', want true or false)
      form field 'exportPlaceholders' is invalid (got 'foo', want true or false)
      form field 'exportNotes' is invalid (got 'foo', want true or false)
      form field 'exportNotesPages' is invalid (got 'foo', want true or false)
      form field 'exportOnlyNotesPages' is invalid (got 'foo', want true or false)
      form field 'exportNotesInMargin' is invalid (got 'foo', want true or false)
      form field 'showTrackedChanges' is invalid (got 'foo', want true or false)
      form field 'failOnMissingFonts' is invalid (got 'foo', want true or false)
      form field 'convertOooTargetToPdfTarget' is invalid (got 'foo', want true or false)
      form field 'exportLinksRelativeFsys' is invalid (got 'foo', want true or false)
      form field 'exportHiddenSlides' is invalid (got 'foo', want true or false)
      form field 'exportHiddenSheets' is invalid (got 'foo', want true or false)
      form field 'skipEmptyPages' is invalid (got 'foo', want true or false)
      form field 'addOriginalDocumentAsStream' is invalid (got 'foo', want true or false)
      form field 'singlePage' is invalid (got 'foo', want true or false)
      form field 'nativeTaggedPdf' is invalid (got 'foo', want true or false)
      form field 'initialView' is invalid (got 'foo', want default, outline or thumbnails)
      form field 'initialPage' is invalid (got '-1', want 1 or more)
      form field 'magnification' is invalid (got 'foo', want default, fitWindow, fitWidth, fitVisible or zoom)
      form field 'zoom' is invalid (got '-1', want 1 or more)
      form field 'pageLayout' is invalid (got 'foo', want default, singlePage, oneColumn or twoColumnRight)
      form field 'resizeWindowToInitialPage' is invalid (got 'foo', want true or false)
      form field 'centerWindow' is invalid (got 'foo', want true or false)
      form field 'openInFullScreenMode' is invalid (got 'foo', want true or false)
      form field 'displayPDFDocumentTitle' is invalid (got 'foo', want true or false)
      form field 'hideViewerMenubar' is invalid (got 'foo', want true or false)
      form field 'hideViewerToolbar' is invalid (got 'foo', want true or false)
      form field 'hideViewerWindowControls' is invalid (got 'foo', want true or false)
      form field 'useTransitionEffects' is invalid (got 'foo', want true or false)
      form field 'openBookmarkLevels' is invalid (got '15', want -1, or 1 to 10)
      form field 'nativeLosslessImageCompression' is invalid (got 'foo', want true or false)
      form field 'nativeQuality' is invalid (got '-1', want 1 or more)
      form field 'nativeReduceImageResolution' is invalid (got 'foo', want true or false)
      form field 'nativeMaxImageResolution' is invalid (got '10', want 75, 150, 300, 600 or 1200)
      form field 'downscaleImagesTo' is invalid (got '-1', want 0 or more)
      form field 'pagesPerExport' is invalid (got '-1', want 0 or more)
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files       | testdata/page_1.docx | file  |
      | nativePages | foo                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      LibreOffice could not apply the pages 'foo' to the document 'page_1.docx'. Check the 'nativePages' form field; valid values look like '1-4', '2' or '1,3,5-7'.
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files    | testdata/protected_page_1.docx | file  |
      | password | bar                            | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      The password for the document 'protected_page_1.docx' is incorrect. Check the 'password' form field.
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/page_1.docx | file  |
      | nativePdfa | foo                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'nativePdfa' is invalid (got 'foo', want PDF/A-1b, PDF/A-2b, PDF/A-3b or PDF/A-4); for another profile, add {"op":"remediate","profile":"PDF/A-2u"} to 'stages'
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files       | testdata/page_1.docx | file  |
      | nativePdfua | foo                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'nativePdfua' is invalid (got 'foo', want PDF/UA-1; for PDF/UA-2, add a remediate stage)
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/page_1.docx | file  |
      | pageLayout | twoColumnLeft        | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'pageLayout' is invalid (got 'twoColumnLeft', want default, singlePage, oneColumn or twoColumnRight)
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/page_1.docx | file  |
      | paperWidth | 8in                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: set 'paperSize', or both 'paperWidth' and 'paperHeight'
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files     | testdata/page_1.docx | file  |
      | paperSize | A7                   | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'paperSize' is invalid (got 'A7', want A0, A1, A2, A3, A4, A5, B4, B5, Letter, Legal or Tabloid)
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx | file  |
      | stages | foo                  | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stages must be a JSON array of objects: invalid character 'o' in literal false (expecting 'a')
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx | file  |
      | stages | [{"op":"foo"}]       | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: unknown operation "foo"; the operations are attach, autotag, clear-metadata, compose, convert-colors, decrypt, delete, detach, encrypt, extract-attachments, extract-text, flatten-form, flatten-transparency, insert, merge, optimize, redact, remediate, render, rotate, select, set-bookmarks, set-form, set-metadata, sign, split, stamp-image, stamp-pdf, stamp-text, timestamp
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.docx | file  |
      | stages | [{"op":"split"}]      | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: split: set "every" or "ranges"
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                     | file  |
      | stages | [{"op":"set-metadata","Title":"Sample"}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is invalid: stage 0: set-metadata: unknown option "Title"; the options are author, creationDate, creator, keywords, modDate, producer, subject and title
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                         | file  |
      | stages | [{"op":"stamp-image","image":"missing.png"}] | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form file 'missing.png' is required; the request has 'page_1.docx'
      """

  # lok ignores a password given for a document that has none.
  Scenario: POST /forms/libreoffice/convert (Password On Unprotected Document)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files    | testdata/page_1.docx | file  |
      | password | foo                  | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # Markdown reads its headings, lists and tables from the structure tree:
  # Gotenberg exports a tagged PDF for it, nativeTaggedPdf left unset.
  @pdf-extract-text
  Scenario: POST /forms/libreoffice/convert (Markdown)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                        | file  |
      | stages | [{"op":"extract-text","format":"markdown"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | page_1.docx.pdf |
      | page_1.docx.md  |
    Then the "page_1.docx.pdf" PDF should be tagged
    Then the "page_1.docx.md" file should match string:
      """
      Page 1

      """

  @pdf-extract-text
  Scenario: POST /forms/libreoffice/convert (Markdown, Drop PDF)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                       | file   |
      | stages                    | [{"op":"extract-text","format":"markdown","dropPdf":true}] | field  |
      | Gotenberg-Output-Filename | foo                                                        | header |
    Then the response status code should be 200
    Then there should be 0 PDF(s) in the response
    Then the "foo.md" file should match string:
      """
      Page 1

      """

  @pdf-merge
  Scenario: POST /forms/libreoffice/convert (Merge)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | files                     | testdata/page_2.docx | file   |
      | stages                    | [{"op":"merge"}]     | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """

  @pdf-merge
  @pdf-split
  Scenario: POST /forms/libreoffice/convert (Merge & Split)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                      | file  |
      | files  | testdata/page_2.docx                      | file  |
      | stages | [{"op":"merge"},{"op":"split","every":1}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | page_1.docx_0.pdf |
      | page_1.docx_1.pdf |
    Then the "page_1.docx_0.pdf" PDF should have 1 page(s)
    Then the "page_1.docx_1.pdf" PDF should have 1 page(s)
    Then the "page_1.docx_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "page_1.docx_1.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """

  @pdf-split
  Scenario: POST /forms/libreoffice/convert (Split Every)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.docx      | file  |
      | stages | [{"op":"split","every":2}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | pages_3.docx_0.pdf |
      | pages_3.docx_1.pdf |
    Then the "pages_3.docx_0.pdf" PDF should have 2 page(s)
    Then the "pages_3.docx_1.pdf" PDF should have 1 page(s)
    Then the "pages_3.docx_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "pages_3.docx_0.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """
    Then the "pages_3.docx_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """

  @pdf-split
  Scenario: POST /forms/libreoffice/convert (Split Ranges)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.docx               | file  |
      | stages | [{"op":"split","ranges":["2","3"]}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | pages_3.docx_0.pdf |
      | pages_3.docx_1.pdf |
    Then the "pages_3.docx_0.pdf" PDF should have 1 page(s)
    Then the "pages_3.docx_1.pdf" PDF should have 1 page(s)
    Then the "pages_3.docx_0.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "pages_3.docx_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """

  @pdf-pages
  Scenario: POST /forms/libreoffice/convert (Select)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.docx           | file  |
      | stages | [{"op":"select","pages":"2-3"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | pages_3.docx.pdf |
    Then the "pages_3.docx.pdf" PDF should have 2 page(s)
    Then the "pages_3.docx.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """
    Then the "pages_3.docx.pdf" PDF should have the following content at page 2:
      """
      Page 3
      """

  @pdf-split
  Scenario: POST /forms/libreoffice/convert (Split Many PDFs - Lot of Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/pages_12.docx     | file  |
      | files  | testdata/pages_3.docx      | file  |
      | stages | [{"op":"split","every":1}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 15 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | pages_3.docx_0.pdf   |
      | pages_3.docx_1.pdf   |
      | pages_3.docx_2.pdf   |
      | pages_12.docx_0.pdf  |
      | pages_12.docx_1.pdf  |
      | pages_12.docx_2.pdf  |
      | pages_12.docx_3.pdf  |
      | pages_12.docx_4.pdf  |
      | pages_12.docx_5.pdf  |
      | pages_12.docx_6.pdf  |
      | pages_12.docx_7.pdf  |
      | pages_12.docx_8.pdf  |
      | pages_12.docx_9.pdf  |
      | pages_12.docx_10.pdf |
      | pages_12.docx_11.pdf |
    Then the "pages_3.docx_0.pdf" PDF should have 1 page(s)
    Then the "pages_3.docx_2.pdf" PDF should have 1 page(s)
    Then the "pages_12.docx_0.pdf" PDF should have 1 page(s)
    Then the "pages_12.docx_11.pdf" PDF should have 1 page(s)
    Then the "pages_3.docx_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "pages_3.docx_2.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """
    Then the "pages_12.docx_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "pages_12.docx_11.pdf" PDF should have the following content at page 1:
      """
      Page 12
      """

  # Each part of a document is exported from a fresh load, then the parts are
  # merged, so LibreOffice holds the pictures of one part at a time.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_12.docx | file   |
      | pagesPerExport            | 5                      | field  |
      | Gotenberg-Output-Filename | foo                    | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 12 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "foo.pdf" PDF should have the following content at page 6:
      """
      Page 6
      """
    Then the "foo.pdf" PDF should have the following content at page 12:
      """
      Page 12
      """

  # The parts follow nativePages, its order included.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export With Native Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_12.docx | file   |
      | nativePages               | 10-12,3-1              | field  |
      | pagesPerExport            | 2                      | field  |
      | Gotenberg-Output-Filename | foo                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 6 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 10
      """
    Then the "foo.pdf" PDF should have the following content at page 3:
      """
      Page 12
      """
    Then the "foo.pdf" PDF should have the following content at page 4:
      """
      Page 3
      """
    Then the "foo.pdf" PDF should have the following content at page 6:
      """
      Page 1
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files          | testdata/pages_12.docx | file  |
      | nativePages    | foo                    | field |
      | pagesPerExport | 2                      | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      LibreOffice could not apply the pages 'foo' to the document 'pages_12.docx'. Check the 'nativePages' form field; valid values look like '1-4', '2' or '1,3,5-7'.
      """

  # A part of hidden slides only would fail: the parts skip them.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export With Hidden Slides)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-hidden-slides.fodp | file   |
      | pagesPerExport            | 1                                       | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Slide 3
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-hidden-slides.fodp | file   |
      | pagesPerExport            | 1                                       | field  |
      | exportHiddenSlides        | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 4 page(s)

  # LibreOffice does not tell the page count of a spreadsheet: it converts in
  # one export.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export With A Spreadsheet)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_PAGES_PER_EXPORT | 1 |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/locale.xlsx | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_12.docx | file   |
      | Gotenberg-Output-Filename | foo                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 12 page(s)
    Then the "foo.pdf" PDF should have the following content at page 12:
      """
      Page 12
      """

  # Each part lays out the whole document again: a document whose pictures fit
  # the memory converts in one export.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export Within Memory)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_MAX_MEMORY | 4GB   |
      | LOG_LEVEL              | debug |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_12.docx | file   |
      | pagesPerExport            | 5                      | field  |
      | Gotenberg-Output-Filename | foo                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 12 page(s)
    Then the Gotenberg container should log the following entries:
      | convert in one export: LibreOffice needs about |
    Then the Gotenberg container should NOT log the following entries:
      | export the document in |

  # Each part loses its links to the pages of another part: Gotenberg adds
  # them back from an export of the whole document with placeholder pictures.
  # The page 5 link points at page 1.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export Keeps Links Across Parts)
    Given I have a Gotenberg container with the following environment variable(s):
      | LOG_LEVEL | debug |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-links.odt | file   |
      | pagesPerExport            | 2                              | field  |
      | Gotenberg-Output-Filename | foo                            | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 6 page(s)
    Then the "foo.pdf" PDF should have a "Link" annotation at page 5
    Then the Gotenberg container should log the following entries:
      | added 2 links between parts, skipped 0 |

  Scenario: POST /forms/libreoffice/convert (Pages Per Export Keeps Links Across Parts With Native PDF/UA-1)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-links.odt | file   |
      | nativePdfua               | PDF/UA-1                       | field  |
      | pagesPerExport            | 2                              | field  |
      | Gotenberg-Output-Filename | foo                            | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should be tagged
    Then the "foo.pdf" PDF should have a "Link" annotation at page 5
    Then the response PDF(s) should be valid "PDF/UA-1" with a tolerance of 2 failed rule(s)

  # Each part holds one slide, so that every link goes to another part.
  Scenario: POST /forms/libreoffice/convert (Pages Per Export Keeps Links And Bookmarks Of Slides)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-slides.odp | file   |
      | pagesPerExport            | 1                                      | field  |
      | Gotenberg-Output-Filename | foo                                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 4 page(s)
    Then the "foo.pdf" PDF should have content matching "Slide One" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Slide Three" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Slide Four" at page 3
    Then the "foo.pdf" PDF links at page 3 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Slide Five" at page 4
    Then the "foo.pdf" PDF links at page 4 should lead to "1, 2, 3, 4, file:///srv/report.docx"
    Then the "foo.pdf" PDF bookmarks should be "One 1, Three 2, Four 3, Five 4"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-slides.odp | file   |
      | pagesPerExport            | 1                                      | field  |
      | nativePages               | 3-4                                    | field  |
      | Gotenberg-Output-Filename | foo                                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have content matching "Slide Three" at page 1
    Then the "foo.pdf" PDF links at page 1 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF should have content matching "Slide Four" at page 2
    Then the "foo.pdf" PDF links at page 2 should lead to "1, 2, file:///srv/report.docx"
    Then the "foo.pdf" PDF bookmarks should be "Three 1, Four 2"

  Scenario: POST /forms/libreoffice/convert (Pages Per Export With Native PDF/A-2b)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files          | testdata/pages_12.docx | file  |
      | nativePdfa     | PDF/A-2b               | field |
      | pagesPerExport | 5                      | field |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-2b" with a tolerance of 0 failed rule(s)

  Scenario: POST /forms/libreoffice/convert (Native PDF/A-1b & PDF/UA-1)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files       | testdata/page_1.docx | file  |
      | nativePdfa  | PDF/A-1b             | field |
      | nativePdfua | PDF/UA-1             | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-1b" with a tolerance of 1 failed rule(s)
    Then the response PDF(s) should be valid "PDF/UA-1" with a tolerance of 3 failed rule(s)

  Scenario: POST /forms/libreoffice/convert (Native PDF/A-4)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files      | testdata/page_1.docx | file  |
      | nativePdfa | PDF/A-4              | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-4" with a tolerance of 0 failed rule(s)

  @pdf-remediate
  Scenario: POST /forms/libreoffice/convert (Remediate PDF/A-2b & PDF/UA-1)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                                                                                          | file  |
      | stages | [{"op":"set-metadata","title":"Page 1"},{"op":"remediate","profile":["PDF/A-2b","PDF/UA-1"],"language":"en"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Remediation-Residual" should be "0"
    Then the response PDF(s) should be valid "PDF/A-2b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should be valid "PDF/UA-1" with a tolerance of 0 failed rule(s)

  # LibreOffice exports PDF/A-4 with PDF/UA as a PDF/UA-2 file that fails
  # PDF/UA-2: the remediate stage pairs them.
  @pdf-remediate
  Scenario: POST /forms/libreoffice/convert (Native PDF/A-4 & PDF/UA)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files       | testdata/page_1.docx | file  |
      | nativePdfa  | PDF/A-4              | field |
      | nativePdfua | PDF/UA-1             | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: form field 'nativePdfa' PDF/A-4 cannot be combined with 'nativePdfua': LibreOffice then claims PDF/UA-2 without meeting it; remove both and add {"op":"remediate","profile":["PDF/A-4","PDF/UA-2"]} to 'stages'
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                                                                                         | file  |
      | stages | [{"op":"set-metadata","title":"Page 1"},{"op":"remediate","profile":["PDF/A-4","PDF/UA-2"],"language":"en"}] | field |
    Then the response status code should be 200
    Then the response header "Gotenberg-Remediation-Residual" should be "0"
    Then the response PDF(s) should be valid "PDF/A-4" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should be valid "PDF/UA-2" with a tolerance of 0 failed rule(s)

  # Merging builds a new document, which loses the conformance of each one:
  # remediate the merged document instead.
  @pdf-merge
  @pdf-remediate
  Scenario: POST /forms/libreoffice/convert (Merge & Remediate PDF/A-1b)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                                     | file  |
      | files  | testdata/page_2.docx                                     | file  |
      | stages | [{"op":"merge"},{"op":"remediate","profile":"PDF/A-1b"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-1b" with a tolerance of 0 failed rule(s)

  # Stages after a split run on every part.
  @pdf-split
  @pdf-remediate
  Scenario: POST /forms/libreoffice/convert (Split & Remediate PDF/A-1b)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.docx                                              | file  |
      | stages | [{"op":"split","every":2},{"op":"remediate","profile":"PDF/A-1b"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 2 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | pages_3.docx_0.pdf |
      | pages_3.docx_1.pdf |
    Then the "pages_3.docx_0.pdf" PDF should have 2 page(s)
    Then the "pages_3.docx_1.pdf" PDF should have 1 page(s)
    Then the "pages_3.docx_0.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "pages_3.docx_1.pdf" PDF should have the following content at page 1:
      """
      Page 3
      """
    Then the response PDF(s) should be valid "PDF/A-1b" with a tolerance of 0 failed rule(s)

  @pdf-metadata
  Scenario: POST /forms/libreoffice/convert (Metadata)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                                                                                                                          | file   |
      | stages                    | [{"op":"set-metadata","title":"Sample","author":"Julien Neuhart","subject":"Sample","keywords":"first, second","creator":"Gotenberg","producer":"Gotenberg"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the "foo.pdf" PDF should have the "Title" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Author" metadata set to "Julien Neuhart"
    Then the "foo.pdf" PDF should have the "Subject" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Keywords" metadata set to "first, second"
    Then the "foo.pdf" PDF should have the "Creator" metadata set to "Gotenberg"
    Then the "foo.pdf" PDF should have the "Producer" metadata set to "Gotenberg"

  @pdf-form
  Scenario: POST /forms/libreoffice/convert (Flatten Form)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx    | file  |
      | stages | [{"op":"flatten-form"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be flatten

  @pdf-encrypt
  Scenario: POST /forms/libreoffice/convert (Encrypt - user password only)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                    | file  |
      | stages | [{"op":"encrypt","userPassword":"foo"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be encrypted

  @pdf-encrypt
  Scenario: POST /forms/libreoffice/convert (Encrypt - both user and owner passwords)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                                          | file  |
      | stages | [{"op":"encrypt","userPassword":"foo","ownerPassword":"bar"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be encrypted

  @pdf-stamp
  Scenario: POST /forms/libreoffice/convert (Stamp Text)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx                               | file  |
      | stages | [{"op":"stamp-text","text":"DRAFT","opacity":0.5}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  @pdf-rotate
  Scenario: POST /forms/libreoffice/convert (Rotate 90)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx         | file   |
      | stages                    | [{"op":"rotate","angle":90}] | field  |
      | Gotenberg-Output-Filename | foo                          | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF page 1 should be rotated by 90 degrees

  Scenario: POST /forms/libreoffice/convert (Native Watermark - Text)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | nativeWatermarkText       | CONFIDENTIAL         | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      CONFIDENTIAL
      """

  Scenario: POST /forms/libreoffice/convert (Native Watermark - Text with Options)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                   | testdata/page_1.docx | file  |
      | nativeWatermarkText     | DRAFT                | field |
      | nativeWatermarkColor    | #ff0000              | field |
      | nativeWatermarkFontSize | 48                   | field |
      | nativeWatermarkRotation | 45                   | field |
      | nativeWatermarkFont     | Courier              | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  Scenario: POST /forms/libreoffice/convert (Native Watermark - Tiled)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                    | testdata/page_1.docx | file  |
      | nativeTiledWatermarkText | CONFIDENTIAL         | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response

  # 0 draws the watermark horizontally, rather than leaving the angle to
  # LibreOffice, which runs it down a portrait page.
  Scenario: POST /forms/libreoffice/convert (Native Watermark - Rotation 0)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | nativeWatermarkText       | DRAFT                | field  |
      | nativeWatermarkRotation   | 0                    | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      DRAFT
      """
    Then the "foo.pdf" PDF text "DRAFT" at page 1 should run at 0 degrees
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | nativeWatermarkText       | DRAFT                | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF text "DRAFT" at page 1 should run at -90 degrees

  # LibreOffice draws the tiled watermark only without the plain one.
  Scenario: POST /forms/libreoffice/convert (Native Watermark - Plain And Tiled)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                    | testdata/page_1.docx | file  |
      | nativeWatermarkText      | DRAFT                | field |
      | nativeTiledWatermarkText | CONFIDENTIAL         | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: set 'nativeWatermarkText' or 'nativeTiledWatermarkText', not both
      """

  # Files a stage reads are uploaded like the documents, and are not converted.
  @pdf-attach
  Scenario: POST /forms/libreoffice/convert (Attach)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                                        | file   |
      | files                     | testdata/embed_1.xml                                                        | file   |
      | files                     | testdata/embed_2.xml                                                        | file   |
      | stages                    | [{"op":"attach","file":"embed_1.xml"},{"op":"attach","file":"embed_2.xml"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                         | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the response PDF(s) should have the "embed_1.xml" file embedded
    Then the response PDF(s) should have the "embed_2.xml" file embedded

  # The Factur-X remediation turns the document into PDF/A-3 and embeds the
  # invoice XML as factur-x.xml, with the Alternative relationship.
  @pdf-remediate
  @factur-x
  Scenario: POST /forms/libreoffice/convert (Factur-X / ZUGFeRD)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                                                     | file   |
      | files                     | testdata/invoice-en16931.xml                                                             | file   |
      | stages                    | [{"op":"remediate","profile":"Factur-X","xml":"invoice-en16931.xml","level":"EN 16931"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                      | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-3b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should have the "factur-x.xml" file embedded with relationship "Alternative"
    Then the response PDF(s) should declare Factur-X XMP with conformance level "EN 16931"

  # The base PDF is already PDF/A-3b.
  @pdf-remediate
  @factur-x
  Scenario: POST /forms/pdf/remediate (Factur-X, already PDF/A-3)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | nativePdfa                | PDF/A-3b             | field  |
      | Gotenberg-Output-Filename | base                 | header |
    Then the response status code should be 200
    When I make a "POST" request to Gotenberg at the "/forms/pdf/remediate" endpoint with the following form data and header(s):
      | files                     | teststore/base.pdf         | file   |
      | files                     | testdata/invoice-basic.xml | file   |
      | profile                   | Factur-X                   | field  |
      | xml                       | invoice-basic.xml          | field  |
      | level                     | BASIC                      | field  |
      | documentType              | ORDER                      | field  |
      | Gotenberg-Output-Filename | foo                        | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-3b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should have the "factur-x.xml" file embedded with relationship "Alternative"
    Then the response PDF(s) should declare Factur-X XMP with conformance level "BASIC"

  # The base PDF is not PDF/A: the remediation converts it to PDF/A-3b.
  @pdf-remediate
  @factur-x
  Scenario: POST /forms/pdf/remediate (Factur-X, converts non-PDF/A input)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | Gotenberg-Output-Filename | plain                | header |
    Then the response status code should be 200
    When I make a "POST" request to Gotenberg at the "/forms/pdf/remediate" endpoint with the following form data and header(s):
      | files                     | teststore/plain.pdf          | file   |
      | files                     | testdata/invoice-en16931.xml | file   |
      | profile                   | Factur-X                     | field  |
      | xml                       | invoice-en16931.xml          | field  |
      | level                     | EN 16931                     | field  |
      | Gotenberg-Output-Filename | foo                          | header |
    Then the response status code should be 200
    Then the response PDF(s) should be valid "PDF/A-3b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should have the "factur-x.xml" file embedded with relationship "Alternative"
    Then the response PDF(s) should declare Factur-X XMP with conformance level "EN 16931"

  @pdf-remediate
  @factur-x
  Scenario: POST /forms/pdf/remediate (Factur-X XRECHNUNG)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | nativePdfa                | PDF/A-3b             | field  |
      | Gotenberg-Output-Filename | base                 | header |
    Then the response status code should be 200
    When I make a "POST" request to Gotenberg at the "/forms/pdf/remediate" endpoint with the following form data and header(s):
      | files                     | teststore/base.pdf             | file   |
      | files                     | testdata/invoice-xrechnung.xml | file   |
      | profile                   | Factur-X                       | field  |
      | xml                       | invoice-xrechnung.xml          | field  |
      | level                     | XRECHNUNG                      | field  |
      | Gotenberg-Output-Filename | foo                            | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the response PDF(s) should be valid "PDF/A-3b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should have the "xrechnung.xml" file embedded with relationship "Alternative"
    Then the response PDF(s) should NOT have the "factur-x.xml" file embedded
    Then the response PDF(s) should declare Factur-X XMP with conformance level "XRECHNUNG"

  @pdf-render
  Scenario: POST /forms/libreoffice/convert (Render)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx              | file  |
      | stages | [{"op":"render","format":"jpeg"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | page_1.docx.pdf    |
      | page_1.docx_1.jpeg |

  # A Factur-X level without the invoice XML is a half-specified request:
  # without the XML, the remediation repairs an existing invoice instead.
  @pdf-remediate
  @factur-x
  Scenario: POST /forms/pdf/remediate (Factur-X Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/remediate" endpoint with the following form data and header(s):
      | files   | testdata/page_1.pdf | file  |
      | profile | Factur-X            | field |
      | level   | EN 16931            | field |
    Then the response status code should be 400
    Then the response header "Content-Type" should be "text/plain; charset=UTF-8"
    Then the response body should match string:
      """
      Invalid form data: remediate: "level" and "documentType" need "xml", the uploaded Factur-X invoice XML to embed; without "xml", the remediation repairs the invoice the PDF already carries
      """

  # Edits run in order on the native PDF/A-3b document, and the remediation
  # comes last, so the output stays PDF/A-3b.
  @pdf-metadata
  @pdf-stamp
  @pdf-rotate
  @pdf-form
  @pdf-attach
  @pdf-remediate
  Scenario: POST /forms/libreoffice/convert (Native PDF/A-3b & Metadata & Stamps & Rotate & Flatten & Attach & Remediate)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                                                                                                                                                                                                                                                                                                                                                                                                                | file   |
      | files                     | testdata/embed_1.xml                                                                                                                                                                                                                                                                                                                                                                                                                                | file   |
      | files                     | testdata/embed_2.xml                                                                                                                                                                                                                                                                                                                                                                                                                                | file   |
      | nativePdfa                | PDF/A-3b                                                                                                                                                                                                                                                                                                                                                                                                                                            | field  |
      | stages                    | [{"op":"set-metadata","title":"Sample","author":"Julien Neuhart","subject":"Sample","creator":"Gotenberg","producer":"Gotenberg"},{"op":"stamp-text","text":"CONFIDENTIAL","opacity":0.3},{"op":"stamp-text","text":"DRAFT","y":50},{"op":"rotate","angle":90},{"op":"flatten-form"},{"op":"attach","file":"embed_1.xml","relationship":"Data"},{"op":"attach","file":"embed_2.xml","relationship":"Data"},{"op":"remediate","profile":"PDF/A-3b"}] | field  |
      | Gotenberg-Output-Filename | foo                                                                                                                                                                                                                                                                                                                                                                                                                                                 | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then there should be the following file(s) in the response:
      | foo.pdf |
    Then the response PDF(s) should be valid "PDF/A-3b" with a tolerance of 0 failed rule(s)
    Then the response PDF(s) should be flatten
    Then the response PDF(s) should have the "embed_1.xml" file embedded with relationship "Data"
    Then the response PDF(s) should have the "embed_2.xml" file embedded with relationship "Data"
    Then the "foo.pdf" PDF page 1 should be rotated by 90 degrees
    Then the "foo.pdf" PDF should have the "Title" metadata set to "Sample"
    Then the "foo.pdf" PDF should have the "Author" metadata set to "Julien Neuhart"

  Scenario: POST /forms/libreoffice/convert (Routes Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_DISABLE_ROUTES | true |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 404

  Scenario: POST /forms/libreoffice/convert (Enable Macros)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_ENABLE_MACROS | true |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the Gotenberg container should log the following entries:
      | --libreoffice-enable-macros (LIBREOFFICE_ENABLE_MACROS) runs the macros of every converted document |

  Scenario: POST /forms/libreoffice/convert (Gotenberg Trace)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files           | testdata/page_1.docx      | file   |
      | Gotenberg-Trace | forms_libreoffice_convert | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the response header "Gotenberg-Trace" should be "forms_libreoffice_convert"
    Then the Gotenberg container should log the following entries:
      | "correlation_id":"forms_libreoffice_convert" |

  @download-from
  Scenario: POST /forms/libreoffice/convert (Download From)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/static/testdata/page_1.docx","extraHttpHeaders":{"X-Foo":"bar"}}] | field |
    Then the response status code should be 200
    Then the file request header "X-Foo" should be "bar"
    Then the response header "Content-Type" should be "application/pdf"

  # A name that leaves Gotenberg is one file name on every system: a drive
  # prefix or a Windows device name never reaches the extractor as such.
  @download-from
  Scenario: POST /forms/libreoffice/convert (Download From With Hostile Filenames)
    Given I have a default Gotenberg container
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/static/testdata/page_1.docx","filename":"C:evil.docx"},{"url":"{helper}/static/testdata/page_2.docx","filename":"CON.docx"}] | field |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be the following file(s) in the response:
      | C_evil.docx.pdf |
      | _CON.docx.pdf   |

  # The outbound filter refuses a download URL the deny-list names, even when
  # the allow-list matches every URL. A refusal stays generic for the client.
  @download-from
  Scenario: POST /forms/libreoffice/convert (Download From In The Deny-List)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DOWNLOAD_FROM_DENY_LIST | ^{helper}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary/page_1.docx"}] | field |
    Then the response status code should be 403
    Then the response body should match string:
      """
      Forbidden
      """
    Then the helper server should NOT have received a canary request

  @webhook
  Scenario: POST /forms/libreoffice/convert (Webhook)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                        | testdata/page_1.docx    | file   |
      | Gotenberg-Output-Filename    | foo                     | header |
      | Gotenberg-Webhook-Url        | {helper}/webhook        | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the webhook request
    Then there should be the following file(s) in the webhook request:
      | foo.pdf |
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  Scenario: POST /forms/libreoffice/convert (Basic Auth)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_BASIC_AUTH             | true |
      | GOTENBERG_API_BASIC_AUTH_USERNAME | foo  |
      | GOTENBERG_API_BASIC_AUTH_PASSWORD | bar  |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 401

  Scenario: POST /foo/forms/libreoffice/convert (Root Path)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_ENABLE_DEBUG_ROUTE | true  |
      | API_ROOT_PATH          | /foo/ |
    When I make a "POST" request to Gotenberg at the "/foo/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"

  # See: https://github.com/gotenberg/gotenberg/issues/1500.
  Scenario: POST /forms/libreoffice/convert (Long Filename)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/Longitudinell_jämförelse_mellan_laserkirurgi_och_strålbehandling_gällande_röstkvalitet_och_självskattad_kommunikation_upp_till_två_år_efter_tidig_stämbandscancer_i_ett_randomiserat_kontrollerat_försök.docx | file   |
      | Gotenberg-Output-Filename | foo                                                                                                                                                                                                                    | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 1 page(s)

  # An embedded image is stored inside the document, not linked, so blocking
  # untrusted linked content leaves it untouched. Guards against over-blocking.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Embedded Image Survives)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-embedded-image.fodt | file   |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 1 image(s)

  # LibreOffice requests the bullet picture an HTML list links: a request the
  # outbound filters refuse is logged with the request's correlation ID, the URL
  # without its query, and the rule.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Refused List Picture Is Logged)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_DENY_LIST | ^http://pictures\\.example\\.com/ |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files           | testdata/libreoffice-list-picture.html | file   |
      | Gotenberg-Trace | blocked-picture                        | header |
    Then the response status code should be 200
    Then the Gotenberg container should log the following entries:
      | "msg":"outbound request blocked by the LibreOffice filters","log_type":"application","correlation_id":"blocked-picture" |
      | "url":"http://pictures.example.com/bullet.png","rule":"deny-list"                                                       |
    Then the Gotenberg container should NOT log the following entries:
      | token=secret |

  # The lists of an HTML page name bullet pictures by path. Only the one uploaded
  # beside the page is drawn: LibreOffice opens no other local file, and draws no
  # placeholder for one that is missing.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Local List Pictures)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-list-local-pictures.html | file   |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "The second list" at page 1
    Then the "foo.pdf" PDF should have 0 image(s)
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/libreoffice-list-beside-picture.html | file |
      | files | testdata/watermark.png                        | file |
    Then the response status code should be 200
    Then there should be 2 PDF(s) in the response
    Then the "libreoffice-list-beside-picture.html.pdf" PDF should have content matching "The second list" at page 1
    Then the "libreoffice-list-beside-picture.html.pdf" PDF should have 1 image(s)

  # An uploaded document always loads from an untrusted location, so LibreOffice
  # refuses to resolve any content it links (absolute file:// path or external
  # URL). Closes the SSRF and local-file-read vector.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Linked External Resource Blocked)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-linked-external.fodt | file   |
      | Gotenberg-Output-Filename | foo                                       | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have 0 image(s)

  # Neither the style sheet an HTML document links on another server nor one
  # uploaded beside it loads. The list picture proves that the server would
  # have seen a request, and the style sheet in the page that its rule, a page
  # break, changes the PDF.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Linked Style Sheet Is Not Loaded)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-stylesheet-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | bullet.png |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-stylesheet-beside.html | file   |
      | files                     | testdata/libreoffice-stylesheet-beside.css  | file   |
      | Gotenberg-Output-Filename | foo                                         | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-stylesheet-inline.html | file   |
      | Gotenberg-Output-Filename | foo                                         | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)

  # Control for the canary scenarios below: with no filter in the way,
  # LibreOffice requests the bullet picture an HTML list links. Without it,
  # a canary that stays silent could mean LibreOffice never tried.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary list picture loads when no filter refuses it)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | bullet.png |

  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary in the deny-list never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_DENY_LIST | ^{helper}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | /canary/bullet.png","rule":"deny-list" |

  # LibreOffice follows a redirect itself, through the proxy again, so the
  # filters see every hop.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary list picture loads through a redirect)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-redirect-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | bullet.png |

  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary redirect into the deny-list never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_DENY_LIST | ^{helper}/canary/ |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-redirect-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | /canary/bullet.png","rule":"deny-list" |

  # Control for the HTTPS canary below: with no filter in the way, LibreOffice
  # opens a tunnel for the HTTPS bullet picture an HTML list links.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (HTTPS canary tunnel opens when no filter refuses it)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-https-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | https |

  # A tunnel only exposes its host and port: the deny-list sees its root URL,
  # so a host rule ending in "/" refuses it.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (HTTPS canary in the deny-list never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_DENY_LIST | ^https://host\\.docker\\.internal:[0-9]+/ |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-https-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | "url":"https://host.docker.internal: |
      | "rule":"deny-list"                   |

  # The helper server resolves to a non-public address. An allow-list match
  # would bypass the check: none here.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary on a non-public address never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_ALLOW_LIST       |      |
      | LIBREOFFICE_DENY_PRIVATE_IPS | true |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | /canary/bullet.png","rule":"private-ip" |

  # Validating a document's signature, LibreOffice asks NSS for the issuer
  # certificate the signer certificate names. NSS's own HTTP client ignores
  # the proxy, so lok refuses every NSS request, whatever the filters allow.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary in a signed document's certificate never leaves)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom              | [{"url":"{helper}/canary-signed/signed.odt"}] | field  |
      | Gotenberg-Output-Filename | foo                                           | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the helper server should NOT have received a canary request

  # The profile's untrusted-referer block does not stop the bullet picture that
  # the HTML of a DOCX (w:altChunk) links. A DOCX has no reason to send
  # requests: the proxy refuses them all.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary in a DOCX's embedded HTML never leaves)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom              | [{"url":"{helper}/canary-altchunk/altchunk.docx"}] | field  |
      | Gotenberg-Output-Filename | foo                                                | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | /canary/altchunk/bullet.png","rule":"document-type" |

  # The HTML of a DOCX links two pictures of the file system: an image, and a
  # bullet whose file is missing. LibreOffice opens neither: for the second, it
  # would draw a placeholder.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Local Pictures in a DOCX's embedded HTML)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-chunk-pictures.docx | file   |
      | Gotenberg-Output-Filename | foo                                      | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "The list" at page 1
    Then the "foo.pdf" PDF should have 0 image(s)

  # The client names the file: LibreOffice reads the DOCX by its content, so the
  # proxy does not take its extension for a page's.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary in the embedded HTML of a DOCX named .html never leaves)
    Given I have a static server
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom              | [{"url":"{helper}/canary-altchunk/altchunk.html"}] | field  |
      | Gotenberg-Output-Filename | foo                                                | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | /canary/altchunk/bullet.png","rule":"document-type" |

  # Control for the scenarios above: once macros run, a document may send
  # requests, and LibreOffice requests what the embedded HTML links. Without
  # it, a canary that stays silent could mean LibreOffice never tried.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary in a DOCX's embedded HTML loads once macros run)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_ENABLE_MACROS | true |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-altchunk/altchunk.docx"}] | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | altchunk/bullet.png |

  # The part of an Excel table starts as an HTML table does. LibreOffice needs it
  # as it is to work out the total, a formula that names a column.
  Scenario: POST /forms/libreoffice/convert (Excel table with a total)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/table.xlsx | file   |
      | Gotenberg-Output-Filename | foo                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "270" at page 1

  # LibreOffice repairs some damaged packages, whose embedded HTML Gotenberg
  # cannot check.
  Scenario: POST /forms/libreoffice/convert (Damaged package)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/damaged.docx | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      LibreOffice could not read the document 'damaged.docx'. Ensure the file is not corrupted and that its extension matches its actual format.
      """

  # The workbook was saved scrolled down to row 37. Without the topLeftCell
  # reset, singlePage would start the page there and drop the header rows,
  # so the "Meteor" column header only appears when the whole sheet is rendered.
  # See https://github.com/gotenberg/gotenberg/issues/1222.
  Scenario: POST /forms/libreoffice/convert (singlePage renders a scrolled workbook in full)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/singlepagesheets-scrolled.xlsx | file   |
      | singlePage                | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have content matching "Meteor" at page 1

  # The margins go around the sheet, whose page grows by as much.
  Scenario: POST /forms/libreoffice/convert (singlePage With Margins)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/singlepagesheets-scrolled.xlsx | file   |
      | singlePage                | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF first page should be 1010.9x1327.3 points
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files                     | testdata/singlepagesheets-scrolled.xlsx | file   |
      | singlePage                | true                                    | field  |
      | marginTop                 | 1in                                     | field  |
      | marginLeft                | 0.5in                                   | field  |
      | nativePdfa                | PDF/A-2b                                | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF first page should be 1046.9x1399.3 points
    Then the response PDF(s) should be valid "PDF/A-2b" with a tolerance of 0 failed rule(s)

  # See: https://github.com/gotenberg/gotenberg/issues/1722.
  Scenario: POST /forms/libreoffice/convert (Stages Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_DISABLE_STAGES | true |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx | file  |
      | stages | [{"op":"merge"}]     | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' is disabled on this instance; send the request without it
      """

  # LibreOffice decodes every picture at its full size, so shrinking them first
  # bounds the memory a conversion needs. Off by default.
  Scenario: POST /forms/libreoffice/convert (Downscale Images)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo                           | header |
      | files                     | testdata/picture_800x600.docx | file   |
    Then the response status code should be 200
    Then the "foo.pdf" PDF images should be 800x600 pixels
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo                           | header |
      | files                     | testdata/picture_800x600.docx | file   |
      | downscaleImagesTo         | 400                           | field  |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "pictures-downscaled"
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF images should be 400x300 pixels
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo                          | header |
      | files                     | testdata/picture_800x600.odt | file   |
      | downscaleImagesTo         | 400                          | field  |
    Then the response status code should be 200
    Then the "foo.pdf" PDF images should be 400x300 pixels
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo                           | header |
      | files                     | testdata/picture_800x600.docx | file   |
      | downscaleImagesTo         | 1000                          | field  |
    Then the response status code should be 200
    Then the "foo.pdf" PDF images should be 800x600 pixels

  # Only JPEG and PNG pictures shrink: the output says that another one did not.
  Scenario: POST /forms/libreoffice/convert (Downscale Images, Unsupported Picture)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files             | testdata/picture_gif.docx | file  |
      | downscaleImagesTo | 400                       | field |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "pictures-not-downscaled"
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files              | testdata/picture_gif.docx | file  |
      | downscaleImagesTo  | 400                       | field |
      | failOnLimitReached | true                      | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The document 'picture_gif.docx' holds 1 picture(s) that cannot be reduced to 400 pixels: neither PNG nor JPEG, in CMYK colors, or too large for the server's memory. Send smaller pictures, or remove the 'failOnLimitReached' form field to convert with them as they are.
      """

  Scenario: POST /forms/libreoffice/convert (Downscale Images Default)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_DOWNSCALE_IMAGES_TO | 400 |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo                           | header |
      | files                     | testdata/picture_800x600.docx | file   |
    Then the response status code should be 200
    Then the "foo.pdf" PDF images should be 400x300 pixels
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | Gotenberg-Output-Filename | foo                           | header |
      | files                     | testdata/picture_800x600.docx | file   |
      | downscaleImagesTo         | 0                             | field  |
    Then the response status code should be 200
    Then the "foo.pdf" PDF images should be 800x600 pixels

  # A conversion over --libreoffice-max-memory fails alone with a 422, which
  # tells the client not to retry it as is, and LibreOffice restarts for the
  # next one. 1MB sits under LibreOffice's own memory, so any conversion
  # exceeds it.
  Scenario: POST /forms/libreoffice/convert (Memory Limit)
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_MAX_MEMORY | 1MB |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 422
    Then the response body should contain string:
      """
      LibreOffice ran out of memory converting the document 'page_1.docx': LibreOffice holds
      """
    Then the response body should contain string:
      """
      MB of memory, over the 1MB of --libreoffice-max-memory (env LIBREOFFICE_MAX_MEMORY). Convert it in smaller parts with the 'pagesPerExport' form field, reduce its pictures with 'downscaleImagesTo', or give the server more memory: the container's memory limit, or --libreoffice-max-memory (env LIBREOFFICE_MAX_MEMORY).
      """
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 422

  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (Canary on an outbound-denied address never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_OUTBOUND_DENY | private |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | /canary/bullet.png","rule":"outbound-deny" |

  # A tunnel exposes its host and port, which is all the outbound rules read.
  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (HTTPS canary on an outbound-denied host never leaves)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_OUTBOUND_DENY | .docker.internal |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-https-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | "url":"https://host.docker.internal: |
      | "rule":"outbound-deny"               |

  @libreoffice-ssrf
  Scenario: POST /forms/libreoffice/convert (HTTPS canary tunnel opens to an outbound-excepted host)
    Given I have a static server
    Given I have a Gotenberg container with the following environment variable(s):
      | LIBREOFFICE_OUTBOUND_DENY        | all                  |
      | LIBREOFFICE_OUTBOUND_DENY_EXCEPT | host.docker.internal |
    When I make a "POST" request to Gotenberg at the "/forms/libreoffice/convert" endpoint with the following form data and header(s):
      | downloadFrom | [{"url":"{helper}/canary-page/testdata/canary-list-picture-https-html/index.html"}] | field |
    Then the response status code should be 200
    Then the helper server should have received the following canary request(s):
      | https |

  # An instance the deprecated LibreOffice flags protect stays protected on the
  # routes that load what a page names without LibreOffice.
  @libreoffice-ssrf
  Scenario: POST /forms/convert/html (Outbound Rules, Deprecated LibreOffice Flags)
    Given I have a Gotenberg container with the following environment variable(s):
      | CHROMIUM_ALLOW_LIST          |      |
      | LIBREOFFICE_ALLOW_LIST       |      |
      | LIBREOFFICE_DENY_PRIVATE_IPS | true |
    Given I have a static server
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | downloadFrom                | [{"url":"{helper}/canary-page/testdata/canary-stylesheet-html/index.html"}] | field |
      | failOnResourceLoadingFailed | true                                                                        | field |
    Then the response status code should be 409
    Then the helper server should NOT have received a canary request
    Then the Gotenberg container should log the following entries:
      | outbound request blocked |
