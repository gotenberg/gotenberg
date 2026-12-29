@convert
@convert-documents
Feature: /forms/convert

  Scenario Outline: POST /forms/convert (<format>)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/<file> | file   |
      | Gotenberg-Output-Filename | foo             | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have <pages> page(s)
    Then the "foo.pdf" PDF should be tagged

    Examples:
      | format           | file                           | pages |
      | DOCX             | pages_3.docx                   | 3     |
      | ODT              | picture_800x600.odt            | 1     |
      | Flat ODT         | libreoffice-comment.fodt       | 1     |
      | XLSX             | locale.xlsx                    | 1     |
      | CSV              | sheet.csv                      | 1     |
      | TSV              | sheet.tsv                      | 1     |
      | PowerPoint Show  | slideshow.ppsx                 | 1     |
      | Macro PowerPoint | slideshow.ppsm                 | 1     |
      | Flat ODP         | libreoffice-hidden-slides.fodp | 2     |
      | Text             | notes.txt                      | 1     |
      | PNG              | watermark.png                  | 1     |
      | RTF              | page_1.rtf                     | 1     |
      | Email            | email.eml                      | 1     |
      | Outlook Email    | email.msg                      | 1     |
      | EPUB             | book.epub                      | 2     |
      | EMF              | drawing.emf                    | 1     |

  Scenario: POST /forms/convert (Many Documents)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx | file   |
      | files                     | testdata/notes.txt   | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/zip"
    Then there should be the following file(s) in the response:
      | foo.zip         |
      | page_1.docx.pdf |
      | notes.txt.pdf   |
    Then the "page_1.docx.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    Then the "notes.txt.pdf" PDF should have the following content at page 1:
      """
      First line of the notes.
      """

  # watermark.png is a picture this route converts, but here a stage reads it.
  Scenario: POST /forms/convert (Stages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                          | file   |
      | files                     | testdata/page_2.docx                                          | file   |
      | files                     | testdata/watermark.png                                        | file   |
      | stages                    | [{"op":"merge"},{"op":"stamp-image","image":"watermark.png"}] | field  |
      | Gotenberg-Output-Filename | foo                                                           | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """

  # One image alone, with no ZIP around it.
  Scenario: POST /forms/convert (Render, Drop PDF)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/page_1.docx                                  | file   |
      | stages                    | [{"op":"render","pages":"1","dpi":36,"dropPdf":true}] | field  |
      | Gotenberg-Output-Filename | foo                                                   | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "image/png"
    Then there should be the following file(s) in the response:
      | foo.png |

  # A document that names no page size comes out as on
  # /forms/libreoffice/convert: the locale sets the paper, but for Word's, and
  # paperSize wins.
  Scenario Outline: POST /forms/convert (Default Paper: <file>, <field> <value>)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/<file> | file   |
      | <field>                   | <value>         | field  |
      | Gotenberg-Output-Filename | foo             | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF first page should be <size> points

    Examples:
      | file              | field     | value | size          |
      | sheet.csv         | locale    |       | 595.28x841.89 |
      | sheet.csv         | locale    | en-US | 612x792       |
      | sheet.csv         | locale    | en-GB | 595.28x841.89 |
      | notes.txt         | locale    |       | 595.28x841.89 |
      | notes.txt         | locale    | fr-CA | 612x792       |
      | no_page_size.docx | locale    |       | 612x792       |
      | no_page_size.docx | locale    | de-DE | 612x792       |
      | no_page_size.docx | paperSize | A4    | 595.28x841.89 |

  Scenario: POST /forms/convert (Paper Size Over The Locale)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/sheet.csv | file   |
      | locale                    | en-US              | field  |
      | paperSize                 | A5                 | field  |
      | Gotenberg-Output-Filename | foo                | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF first page should be 419.53x595.28 points

  Scenario Outline: POST /forms/convert (All Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/<file> | file   |
      | pages                     | all             | field  |
      | Gotenberg-Output-Filename | foo             | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have <pages> page(s)

    Examples:
      | file         | pages |
      | pages_3.docx | 3     |
      | sheet.csv    | 1     |

  Scenario: POST /forms/convert (Paper Size, Landscape & Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_12.docx | file   |
      | paperSize                 | A5                     | field  |
      | landscape                 | true                   | field  |
      | pages                     | 2-3                    | field  |
      | Gotenberg-Output-Filename | foo                    | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF should be set to landscape orientation
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 2
      """

  # The document has two portrait pages, then a landscape one.
  Scenario: POST /forms/convert (Paper Size Keeps The Orientation Of Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperSize                 | Letter                               | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF page 1 should be 612x792 points
    Then the "foo.pdf" PDF page 3 should be 792x612 points
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperSize                 | Letter                               | field  |
      | landscape                 | false                                | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF page 1 should be 612x792 points
    Then the "foo.pdf" PDF page 3 should be 612x792 points
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fodt | file   |
      | paperWidth                | 8.5                                  | field  |
      | paperHeight               | 11                                   | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF page 1 should be 612x792 points
    Then the "foo.pdf" PDF page 3 should be 612x792 points
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-hidden-slides.fodp | file   |
      | paperSize                 | A4                                      | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 2 page(s)
    Then the "foo.pdf" PDF page 1 should be 841.89x595.28 points

  Scenario: POST /forms/convert (Low Paper)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files       | testdata/page_1.docx | file  |
      | paperWidth  | 4                    | field |
      | paperHeight | 0.2                  | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      leaves no room for text
      """

  Scenario: POST /forms/convert (Margins & Fit To Pages)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/wide.csv | file   |
      | Gotenberg-Output-Filename | foo               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 6 page(s)
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/wide.csv | file   |
      | fitToPagesWide            | 1                 | field  |
      | Gotenberg-Output-Filename | foo               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/wide.csv | file   |
      | singlePage                | true              | field  |
      | marginTop                 | 1in               | field  |
      | marginLeft                | 0.5in             | field  |
      | Gotenberg-Output-Filename | foo               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF first page should be 1333.8x840 points
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files     | testdata/page_1.docx | file  |
      | marginTop | 20                   | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The margins leave no room for the content on a page of the document 'page_1.docx'. Lower the 'marginTop' form field.
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files          | testdata/page_1.docx | file  |
      | fitToPagesWide | 1                    | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'fitToPagesWide' applies to spreadsheets, and the request has none
      """

  Scenario: POST /forms/convert (Text Document On A Single Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.docx | file   |
      | singlePage                | true                  | field  |
      | Gotenberg-Output-Filename | foo                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "Page 3" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.docx | file   |
      | singlePage                | true                  | field  |
      | paperSize                 | A5                    | field  |
      | Gotenberg-Output-Filename | foo                   | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files      | testdata/pages_3.docx | file  |
      | singlePage | true                  | field |
      | pages      | 1                     | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: 'singlePage' makes one page of a text document or an email: remove 'pages'
      """

  Scenario: POST /forms/convert (Notes)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-comment.fodt | file   |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have a "Text" annotation at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-comment.fodt | file   |
      | exportNotes               | true                              | field  |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have a "Text" annotation at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-comment.fodt | file   |
      | exportNotesInMargin       | true                              | field  |
      | Gotenberg-Output-Filename | foo                               | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have a "Text" annotation at page 1
    Then the "foo.pdf" PDF should have content matching "Please check" at page 1, artifacts included
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files               | testdata/libreoffice-comment.fodt | file  |
      | exportNotes         | true                              | field |
      | exportNotesInMargin | true                              | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: set 'exportNotes' or 'exportNotesInMargin', not both
      """

  Scenario: POST /forms/convert (Handouts)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-hidden-slides.fodp | file   |
      | slidesPerPage             | 2                                       | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "Slide 1" at page 1
    Then the "foo.pdf" PDF should have content matching "Slide 3" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files         | testdata/libreoffice-hidden-slides.fodp | file  |
      | slidesPerPage | 5                                       | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'slidesPerPage' is invalid (got '5', want 1, 2, 3, 4, 6 or 9)
      """

  Scenario: POST /forms/convert (Hidden Slides)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-hidden-slides.fodp | file   |
      | exportHiddenSlides        | true                                    | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 4 page(s)

  Scenario: POST /forms/convert (Tracked Changes)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/tracked_changes.docx | file   |
      | Gotenberg-Output-Filename | foo                           | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have the following content at page 1:
      """
      Deleted text.
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/tracked_changes.docx | file   |
      | showTrackedChanges        | true                          | field  |
      | Gotenberg-Output-Filename | foo                           | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Deleted text.
      """

  Scenario: POST /forms/convert (Sheets)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | sheets                    | [2]                                  | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "Small" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.fods | file   |
      | sheets                    | ["Small"]                            | field  |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "Small" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files  | testdata/libreoffice-page-setup.fods | file  |
      | sheets | [3]                                  | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data for the document 'libreoffice-page-setup.fods': the workbook has no sheet 3: it has 2
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files  | testdata/libreoffice-page-setup.fods | file  |
      | sheets | ["Small",1]                          | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'sheets' is invalid (got '["Small",1]', want a JSON array of sheet names, such as ["Budget","2026"], or of sheet numbers from 1, such as [1,3])
      """

  # The file stores 5 as the result of twice 10.
  Scenario: POST /forms/convert (Recalculate)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/stale_formula.xlsx | file   |
      | Gotenberg-Output-Filename | foo                         | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "10 +5" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/stale_formula.xlsx | file   |
      | recalculate               | true                        | field  |
      | Gotenberg-Output-Filename | foo                         | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "10 +20" at page 1

  # The sheet prints four pages, two across and two down.
  Scenario: POST /forms/convert (Repeated Rows, Gridlines & Headings)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 4 page(s)
    Then the "foo.pdf" PDF should NOT have content matching "R1C1" at page 2, artifacts included
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/libreoffice-page-setup.csv | file   |
      | repeatRows                | 1                                   | field  |
      | printHeadings             | true                                | field  |
      | printGridlines            | true                                | field  |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "R1C1" at page 2, artifacts included
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files      | testdata/libreoffice-page-setup.csv | file  |
      | repeatRows | 1                                   | field |
      | singlePage | true                                | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: 'singlePage' makes one page of a sheet, which repeats no row: remove 'repeatRows'
      """

  # A file that names no encoding and is not UTF-8. Its separator is found.
  Scenario: POST /forms/convert (CSV Encoding, Separator & Types)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/windows_1252.csv | file   |
      | Gotenberg-Output-Filename | foo                       | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "encoding-guessed"
    Then the "foo.pdf" PDF should have content matching "Hélène +1,50" at page 1
    Then the "foo.pdf" PDF should NOT have content matching ";" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/windows_1252.csv | file   |
      | locale                    | pl-PL                     | field  |
      | Gotenberg-Output-Filename | foo                       | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be ""
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/sheet.tsv | file   |
      | Gotenberg-Output-Filename | foo                | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be ""
    Then the "foo.pdf" PDF should have content matching "Alice +100" at page 1

  Scenario: POST /forms/convert (CSV Separators)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/sheet_semicolon.csv | file   |
      | csvSeparators             | ;                            | field  |
      | Gotenberg-Output-Filename | foo                          | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching ";" at page 1
    Then the "foo.pdf" PDF should have content matching "Alice" at page 1

  # Excel reads a first line sep=; as the separator of the file, and hides it.
  Scenario: POST /forms/convert (CSV Separator Line)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/separator-line.csv | file   |
      | Gotenberg-Output-Filename | foo                         | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "sep=" at page 1
    Then the "foo.pdf" PDF should have content matching "Hélène +1,50" at page 1
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/separator-line.csv | file   |
      | csvSeparators             | ,                           | field  |
      | Gotenberg-Output-Filename | foo                         | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should NOT have content matching "sep=" at page 1
    Then the "foo.pdf" PDF should have content matching "Hélène;1 +50" at page 1

  Scenario: POST /forms/convert (File Name)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/file-name.fods | file   |
      | Gotenberg-Output-Filename | foo                     | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be ""
    Then the "foo.pdf" PDF should have content matching "'file-name.fods'#.Budget" at page 1

  Scenario: POST /forms/convert (Column Wider Than The Page)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/wide-column.fods | file   |
      | fitToPagesWide            | 1                         | field  |
      | Gotenberg-Output-Filename | foo                       | header |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be ""
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have content matching "Left edge" at page 1
    Then the "foo.pdf" PDF should have content matching "Right edge" at page 1

  Scenario: POST /forms/convert (Password)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/protected_page_1.docx | file   |
      | password                  | foo                            | field  |
      | Gotenberg-Output-Filename | foo                            | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/protected_page_1.docx | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The document 'protected_page_1.docx' is password-protected. Provide its password in the 'password' form field.
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files    | testdata/protected_page_1.docx | file  |
      | password | bar                            | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The password for the document 'protected_page_1.docx' is incorrect. Check the 'password' form field.
      """

  Scenario: POST /forms/convert (Missing Fonts)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/missing_font.docx | file |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "missing-fonts"
    Then the Gotenberg container should log the following entries:
      | Gotenberg Missing Font         |
      | "filename":"missing_font.docx" |
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files              | testdata/missing_font.docx | file  |
      | failOnMissingFonts | true                       | field |
    Then the response status code should be 409
    Then the response body should match string:
      """
      The document 'missing_font.docx' uses fonts that are not installed: Gotenberg Missing Font. Install them on the server, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.
      """

  Scenario: POST /forms/convert (Missing Symbol Font)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/wingdings.docx | file |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "missing-fonts"
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files              | testdata/wingdings.docx | file  |
      | failOnMissingFonts | true                    | field |
    Then the response status code should be 409
    Then the response body should match string:
      """
      The document 'wingdings.docx' uses fonts that are not installed: Wingdings. Install them on the server, or remove the 'failOnMissingFonts' form field to convert with replacement fonts.
      """

  Scenario: POST /forms/convert (No Warnings)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files              | testdata/page_1.docx | file  |
      | failOnMissingFonts | true                 | field |
      | failOnLimitReached | true                 | field |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be ""

  # The picture has 480,000 pixels.
  Scenario: POST /forms/convert (Limit Reached)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_MAX_IMAGE_PIXELS | 100000 |
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/picture_800x600.docx | file |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "limit-reached"
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files              | testdata/picture_800x600.docx | file  |
      | failOnLimitReached | true                          | field |
    Then the response status code should be 422
    Then the response body should match string:
      """
      The document 'picture_800x600.docx' holds a picture too large to keep whole: a 800 by 600 picture, past the limit of 100000 pixels. Send a smaller picture, remove the 'failOnLimitReached' form field to convert with it reduced, or raise --pdf-max-image-pixels (env PDF_MAX_IMAGE_PIXELS), now 100000 pixels
      """

  Scenario: POST /forms/convert (Memory Limit)
    Given I have a Gotenberg container with the following environment variable(s):
      | CONVERT_MAX_MEMORY | 1MiB |
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/pages_12.docx | file |
    Then the response status code should be 422
    Then the response body should contain string:
      """
      --convert-max-memory (env CONVERT_MAX_MEMORY), now 1MiB
      """

  Scenario: POST /forms/convert (Queue Full)
    Given I have a Gotenberg container with the following environment variable(s):
      | CONVERT_MAX_CONCURRENCY | 1 |
      | CONVERT_MAX_QUEUE_SIZE  | 1 |
    When I make 8 concurrent "POST" requests to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/pages_12.docx | file |
    Then at least one concurrent response status code should be 200
    Then at least one concurrent response status code should be 429
    Then at least one concurrent response body should contain string:
      """
      CONVERT_MAX_QUEUE_SIZE
      """

  # Ignoring the field would drop the encryption and still answer 200.
  Scenario: POST /forms/convert (Stages Sent As A File)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files  | testdata/page_1.docx | file |
      | stages | testdata/page_1.docx | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'stages' arrived as a file; send it as text, without a filename
      """

  Scenario: POST /forms/convert (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | pages | 1 | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      no document to convert
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/bomb.zip | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      this route does not read 'bomb.zip'
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      /forms/convert/html
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files         | testdata/page_1.docx | file  |
      | csvSeparators | ;                    | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'csvSeparators' applies to .csv and .tsv files, and the request has none
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file  |
      | pages | 40                   | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      form field 'pages' is invalid (got '40') for the document 'page_1.docx'
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files       | testdata/page_1.docx | file  |
      | nativePages | 1                    | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'nativePages' is unknown to this route; this route takes 'pages'
      """

  # PDF/A-2b forbids the attached file, PDF/A-3b keeps it.
  Scenario: POST /forms/convert (Email Attachment & PDF/A)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files  | testdata/email.eml                        | file  |
      | stages | [{"op":"remediate","profile":"PDF/A-3b"}] | field |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should be "resource-no-network: some pictures of an email or a book are on the network and are left out; loading them would tell the sender of an email that it was opened"
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files  | testdata/email.eml                        | file  |
      | stages | [{"op":"remediate","profile":"PDF/A-2b"}] | field |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "attachment-removed"

  Scenario Outline: POST /forms/convert (Email Attachments)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                     | testdata/<file> | file   |
      | emailAttachments          | <value>         | field  |
      | Gotenberg-Output-Filename | foo             | header |
    Then the response status code should be 200
    Then there should be 1 PDF(s) in the response
    Then the "foo.pdf" PDF should have <pages> page(s)

    Examples:
      | file      | value    | pages |
      | email.eml | embedded | 1     |
      | email.eml | listed   | 1     |
      | email.eml | merged   | 2     |

  Scenario: POST /forms/convert (Bad Email Attachments)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files            | testdata/email.eml | file  |
      | emailAttachments | attached           | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'emailAttachments' is invalid (got 'attached', want embedded, listed or merged)
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files            | testdata/page_1.docx | file  |
      | emailAttachments | merged               | field |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: form field 'emailAttachments' applies to .eml and .msg files, and the request has none
      """

  Scenario: POST /forms/convert (Encrypted Email)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/email_encrypted.eml | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      The email 'email_encrypted.eml' is encrypted. Open it in the mail application of its recipient, and send a decrypted copy.
      """

  Scenario: POST /forms/convert (Corrupted Document)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/broken.png | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      Gotenberg could not read the document 'broken.png'
      """

  Scenario: POST /forms/convert (Disabled)
    Given I have a Gotenberg container with the following environment variable(s):
      | API_DISABLE | convert |
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files | testdata/page_1.docx | file |
    Then the response status code should be 404
    When I make a "POST" request to Gotenberg at the "/forms/convert/html" endpoint with the following form data and header(s):
      | files | testdata/page-1-html/index.html | file |
    Then the response status code should be 404

  @webhook
  Scenario: POST /forms/convert (Webhook)
    Given I have a default Gotenberg container
    Given I have a webhook server
    When I make a "POST" request to Gotenberg at the "/forms/convert" endpoint with the following form data and header(s):
      | files                        | testdata/missing_font.docx | file   |
      | Gotenberg-Webhook-Url        | {helper}/webhook           | header |
      | Gotenberg-Webhook-Events-Url | {helper}/webhook/events    | header |
    Then the response status code should be 204
    When I wait for the asynchronous request to the webhook
    Then the webhook request header "Content-Type" should be "application/pdf"
    Then the webhook request header "Gotenberg-Warnings" should contain "missing-fonts"
    Then there should be 1 PDF(s) in the webhook request
