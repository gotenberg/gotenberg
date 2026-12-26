@pdf
@pdf-colors
Feature: /forms/pdf/{convert-colors|flatten-transparency}

  Scenario: POST /forms/pdf/convert-colors (Gray)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/convert-colors" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.pdf | file   |
      | target                    | gray                 | field  |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have the following content at page 2:
      """
      Page 2
      """

  Scenario: POST /forms/pdf/convert-colors (Bad Request)
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/convert-colors" endpoint with the following form data and header(s):
      | files  | testdata/pages_3.pdf | file  |
      | target | foo                  | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      "target" must be cmyk, rgb, gray or output-intent, got "foo"
      """

  Scenario: POST /forms/pdf/flatten-transparency
    Given I have a default Gotenberg container
    When I make a "POST" request to Gotenberg at the "/forms/pdf/flatten-transparency" endpoint with the following form data and header(s):
      | files                     | testdata/pages_3.pdf | file   |
      | Gotenberg-Output-Filename | foo                  | header |
    Then the response status code should be 200
    Then the response header "Content-Type" should be "application/pdf"
    Then the "foo.pdf" PDF should have 3 page(s)
    Then the "foo.pdf" PDF should have the following content at page 3:
      """
      Page 3
      """

  # A progressive JPEG past the limit cannot be read at a lower resolution: the
  # composite leaves it out, and says so.
  Scenario: POST /forms/pdf/pipe (Flatten Transparency, Picture Over The Limit)
    Given I have a Gotenberg container with the following environment variable(s):
      | PDF_MAX_IMAGE_PIXELS | 1000 |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files  | testdata/progressive_jpeg.pdf                                                                                  | file  |
      | files  | testdata/watermark.png                                                                                         | file  |
      | stages | [{"op":"stamp-image","image":"watermark.png","opacity":0.5,"position":"center"},{"op":"flatten-transparency"}] | field |
    Then the response status code should be 200
    Then the response header "Gotenberg-Warnings" should contain "picture-unreadable"
    Then the Gotenberg container should log the following entries:
      | "code":"picture-unreadable" |
    When I make a "POST" request to Gotenberg at the "/forms/pdf/pipe" endpoint with the following form data and header(s):
      | files              | testdata/progressive_jpeg.pdf                                                                                  | file  |
      | files              | testdata/watermark.png                                                                                         | file  |
      | stages             | [{"op":"stamp-image","image":"watermark.png","opacity":0.5,"position":"center"},{"op":"flatten-transparency"}] | field |
      | failOnLimitReached | true                                                                                                           | field |
    Then the response status code should be 400
    Then the response body should contain string:
      """
      Stage 'flatten-transparency' failed on 'progressive_jpeg.pdf': 1 image(s) cannot be drawn at their full resolution
      """
