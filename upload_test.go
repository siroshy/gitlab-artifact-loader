package main

import (
	"testing"

	"fyne.io/fyne/v2/test"
)

func TestReleaseURLFillsUploadForm(t *testing.T) {
	a := test.NewApp()
	window := a.NewWindow("Upload")
	defer window.Close()
	d := &desktop{window: window, store: &configStore{}}
	upload := newUploadScreen(d, uploadDefaults{})
	window.SetContent(upload.content)
	if err := upload.fillFromReleaseURL("https://git.example.com/group/project/-/releases/1.3.0"); err != nil {
		t.Fatal(err)
	}
	fields := upload.form.values()
	if fields.BaseURL != "https://git.example.com" || fields.Project != "group/project" ||
		fields.Version != "1.3.0" || fields.ReleaseTag != "1.3.0" || fields.AddToRelease {
		t.Fatalf("unexpected release prefill %+v", fields)
	}
	test.Tap(upload.form.addLink)
	if !upload.form.values().AddToRelease {
		t.Fatal("the release checkbox did not enable link publication")
	}
}
