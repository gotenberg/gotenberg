@convert
@convert-markdown
Feature: /forms/convert/markdown

  Scenario: POST /forms/convert/markdown (Single File)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/markdown" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-markdown/page_1.md | file   |
      | Gotenberg-Output-Filename | foo                                 | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 1 page(s)
    Then the "foo.pdf" PDF should have the following content at page 1:
      """
      Page 1
      """

  Scenario: POST /forms/convert/markdown (Template)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/markdown" endpoint with the following form data and header(s):
      | files                     | testdata/pages-3-markdown/index.html | file   |
      | files                     | testdata/pages-3-markdown/page_1.md  | file   |
      | files                     | testdata/pages-3-markdown/page_2.md  | file   |
      | files                     | testdata/pages-3-markdown/page_3.md  | file   |
      | Gotenberg-Output-Filename | foo                                  | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have the following content at page 3:
      """
      Page 3
      """

  Scenario: POST /forms/convert/markdown (Header Pages & First Page Number)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/markdown" endpoint with the following form data and header(s):
      | files                     | testdata/page-1-markdown/page_1.md      | file   |
      | files                     | testdata/header-footer-html/header.html | file   |
      | files                     | testdata/header-footer-html/footer.html | file   |
      | headerPages               | !1                                      | field  |
      | firstPageNumber           | 5                                       | field  |
      | Gotenberg-Output-Filename | foo                                     | header |
    Then the response status code should be 200
    Then the "foo.pdf" PDF should have content matching "5 of 5" at page 1, artifacts included

  Scenario: POST /forms/convert/markdown (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/convert/markdown" endpoint with the following form data and header(s):
      | files | testdata/pages-3-markdown/index.html | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      no file with the extension .md; the request has 'index.html'
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert/markdown" endpoint with the following form data and header(s):
      | files | testdata/pages-3-markdown/page_1.md | file |
      | files | testdata/pages-3-markdown/page_2.md | file |
    Then the response status code should be 400
    Then the response body should match string:
      """
      Invalid form data: 2 Markdown files need an 'index.html' that says where each goes, with {{ toHTML "page_1.md" }}
      """
    When I make a "POST" request to Gotenberg at the "/forms/convert/markdown" endpoint with the following form data and header(s):
      | files | testdata/pages-3-markdown/index.html | file |
      | files | testdata/pages-3-markdown/page_1.md  | file |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      page_2.md
      """
