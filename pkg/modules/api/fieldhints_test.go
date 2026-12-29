package api

import "testing"

func TestFormData_unknownFieldHint(t *testing.T) {
	mock := &ContextMock{Context: new(Context)}
	form := mock.FormData()
	form.String("landscape", new(string)).String("pages", new(string)).String("nativeBookmarks", new(string))

	for field, want := range map[string]string{
		"files":            "send it as a file, with a filename",
		"landscpae":        "did you mean 'landscape'?",
		"nativePages":      "this route takes 'pages'",
		"bookmarks":        "this route takes 'nativeBookmarks'",
		"nativePdfa":       "only /forms/libreoffice/convert takes it",
		"waitForSelector":  "only the /forms/chromium routes take it",
		"csvSeparators":    "only /forms/convert and /forms/libreoffice/convert take it",
		"slidesPerPage":    "only /forms/convert takes it",
		"emailAttachments": "only /forms/convert takes it",
		"exportNotes":      "only /forms/convert and /forms/libreoffice/convert take it",
		"native":           "",
		"foo":              "",
	} {
		if got := form.unknownFieldHint(field); got != want {
			t.Errorf("unknownFieldHint(%q) = %q, want %q", field, got, want)
		}
	}
}

func TestFormData_receivedFiles(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{name: "none", want: "; the request has no file"},
		{name: "two", files: map[string]string{"b.txt": "", "a.txt": ""}, want: "; the request has 'a.txt', 'b.txt'"},
		{name: "many", files: map[string]string{"1": "", "2": "", "3": "", "4": "", "5": "", "6": "", "7": ""}, want: "; the request has '1', '2', '3', '4', '5' and 2 more"},
		{name: "an archive", files: map[string]string{"site.ZIP": ""}, want: "; the request has 'site.ZIP'; send a zip archive in the 'archives' form field to unpack it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &ContextMock{Context: new(Context)}
			mock.SetFiles(tc.files)
			if got := mock.FormData().receivedFiles(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
