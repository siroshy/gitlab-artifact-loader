package main

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

type uploadForm struct {
	content     fyne.CanvasObject
	baseURL     *widget.Entry
	template    *widget.Entry
	project     *widget.Entry
	packageName *widget.Entry
	version     *widget.Entry
	filename    *widget.Entry
	localFile   *widget.Entry
	token       *widget.Select
	addLink     *widget.Check
	tag         *widget.Entry
	assetName   *widget.Entry
}

func newUploadForm(window fyne.Window, defaults uploadDefaults, tokens []gitLabToken) *uploadForm {
	f := &uploadForm{
		baseURL: widget.NewEntry(), template: widget.NewEntry(), project: widget.NewEntry(),
		packageName: widget.NewEntry(), version: widget.NewEntry(), filename: widget.NewEntry(),
		localFile: widget.NewEntry(), token: widget.NewSelect(nil, nil),
		addLink: widget.NewCheck("Добавить ссылку к релизу", nil), tag: widget.NewEntry(), assetName: widget.NewEntry(),
	}
	f.baseURL.SetPlaceHolder("https://git.example.com")
	f.template.SetPlaceHolder(defaultUploadTemplate)
	f.project.SetPlaceHolder("ID или полный путь проекта")
	f.token.PlaceHolder = "Выберите токен"
	filePicker := widget.NewButton("Обзор…", func() {
		dialog.ShowFileOpen(func(reader fyne.URIReadCloser, err error) {
			if err != nil {
				dialog.ShowError(err, window)
				return
			}
			if reader == nil {
				return
			}
			defer reader.Close()
			if reader.URI().Scheme() != "file" {
				dialog.ShowError(errors.New("выберите локальный файл"), window)
				return
			}
			f.localFile.SetText(reader.URI().Path())
		}, window)
	})
	form := widget.NewForm(
		widget.NewFormItem("Базовый URL", f.baseURL),
		widget.NewFormItem("Шаблон URL", f.template),
		widget.NewFormItem("Проект", f.project),
		widget.NewFormItem("Имя пакета", f.packageName),
		widget.NewFormItem("Версия пакета", f.version),
		widget.NewFormItem("Локальный файл", container.NewBorder(nil, nil, nil, filePicker, f.localFile)),
		widget.NewFormItem("Имя файла в реестре", f.filename),
		widget.NewFormItem("Токен GitLab", f.token),
	)
	release := widget.NewForm(
		widget.NewFormItem("Тег существующего релиза", f.tag),
		widget.NewFormItem("Имя ссылки в Assets", f.assetName),
	)
	release.Hide()
	f.addLink.OnChanged = func(checked bool) {
		if checked {
			release.Show()
		} else {
			release.Hide()
		}
	}
	f.localFile.OnChanged = func(string) { f.refreshFilePlaceholders() }
	f.filename.OnChanged = func(string) { f.refreshFilePlaceholders() }
	f.version.OnChanged = func(text string) {
		if text == "" {
			text = "Версия пакета"
		}
		f.tag.SetPlaceHolder(text)
	}
	f.fill(defaults, tokens)
	f.content = container.NewVBox(form, f.addLink, release)
	return f
}

func (f *uploadForm) refreshFilePlaceholders() {
	filename := "Имя локального файла"
	if f.localFile.Text != "" {
		filename = filepath.Base(f.localFile.Text)
	}
	f.filename.SetPlaceHolder(filename)
	if name := strings.TrimSpace(f.filename.Text); name != "" {
		filename = filepath.Base(name)
	}
	f.assetName.SetPlaceHolder(filename)
}

func (f *uploadForm) fill(values uploadDefaults, tokens []gitLabToken) {
	f.baseURL.SetText(values.BaseURL)
	f.template.SetText(values.URLTemplate)
	f.project.SetText(values.Project)
	f.packageName.SetText(values.Package)
	f.version.SetText(values.Version)
	f.localFile.SetText(values.LocalFile)
	f.filename.SetText(values.Filename)
	f.tag.SetText(values.ReleaseTag)
	f.assetName.SetText(values.AssetName)
	f.addLink.SetChecked(values.AddToRelease)
	f.refreshFilePlaceholders()
	f.version.OnChanged(f.version.Text)
	f.refreshTokens(tokens, values.TokenName)
}

func (f *uploadForm) refreshTokens(tokens []gitLabToken, selected string) {
	options := make([]string, 0, len(tokens))
	base, _ := parseGitLabURL(f.baseURL.Text)
	for _, token := range tokens {
		if base == nil || token.Origin == serverOrigin(base) {
			options = append(options, token.Name)
		}
	}
	f.token.SetOptions(options)
	f.token.ClearSelected()
	if selected != "" {
		f.token.SetSelected(selected)
	}
}

func (f *uploadForm) values() uploadDefaults {
	return uploadDefaults{
		BaseURL: strings.TrimSpace(f.baseURL.Text), URLTemplate: strings.TrimSpace(f.template.Text),
		Project: strings.TrimSpace(f.project.Text), Package: strings.TrimSpace(f.packageName.Text),
		Version: strings.TrimSpace(f.version.Text), Filename: strings.TrimSpace(f.filename.Text),
		LocalFile: f.localFile.Text, TokenName: f.token.Selected, AddToRelease: f.addLink.Checked,
		ReleaseTag: strings.TrimSpace(f.tag.Text), AssetName: strings.TrimSpace(f.assetName.Text),
	}
}

type uploadScreen struct {
	owner    *desktop
	form     *uploadForm
	client   gitLabClient
	content  fyne.CanvasObject
	status   *widget.Label
	progress *widget.ProgressBar
	submit   *widget.Button
	stop     *widget.Button
	retry    *widget.Button
	pending  uploadJob
	cancel   context.CancelFunc
	runID    uint64
}

func newUploadScreen(d *desktop, defaults uploadDefaults) *uploadScreen {
	u := &uploadScreen{
		owner: d, form: newUploadForm(d.window, defaults, d.store.tokens), client: newGitLabClient(),
		status: wrappedLabel(""), progress: widget.NewProgressBar(),
	}
	u.form.baseURL.OnChanged = func(string) { u.refreshTokens(u.form.token.Selected) }
	u.submit = widget.NewButton("Загрузить", u.submitUpload)
	u.submit.Importance = widget.HighImportance
	u.stop = widget.NewButton("Отменить", func() {
		if u.cancel != nil {
			u.cancel()
			u.stop.Disable()
		}
	})
	u.stop.Hide()
	u.retry = widget.NewButton("Повторить добавление ссылки", u.retryLink)
	u.retry.Hide()
	u.progress.Hide()
	fromRelease := widget.NewButton("Заполнить по URL релиза…", u.promptReleaseURL)
	actions := container.NewVBox(container.NewHBox(u.submit, u.stop, u.retry), u.progress, u.status)
	u.content = container.NewPadded(container.NewBorder(container.NewHBox(fromRelease), actions, nil, nil, container.NewVScroll(u.form.content)))
	return u
}

func (u *uploadScreen) refreshTokens(selected string) {
	u.form.refreshTokens(u.owner.store.tokens, selected)
}

func (u *uploadScreen) submitUpload() {
	fields := u.form.values()
	token := u.owner.tokenByName(fields.TokenName)
	job, err := newUploadJob(fields, token)
	if err != nil {
		u.status.SetText(err.Error())
		return
	}
	u.pending = uploadJob{}
	u.start(job, false)
}

func (u *uploadScreen) retryLink() {
	job := u.pending
	token := u.owner.tokenByName(u.form.token.Selected)
	target, err := url.Parse(job.packageURL)
	if err != nil || target.Host == "" || token.Value == "" || token.Origin != serverOrigin(target) {
		u.status.SetText("Выберите токен сервера, на который был загружен файл")
		return
	}
	job.token = token.Value
	u.start(job, true)
}

func (u *uploadScreen) start(job uploadJob, linkOnly bool) {
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.runID++
	id := u.runID
	u.submit.Disable()
	u.retry.Hide()
	u.stop.Enable()
	u.stop.Show()
	if linkOnly {
		u.status.SetText("Добавляем ссылку к релизу…")
	} else {
		u.status.SetText("Загружаем файл…")
		u.progress.SetValue(0)
		u.progress.Show()
	}
	go func() {
		defer cancel()
		uploaded := true
		var err error
		if linkOnly {
			var linked bool
			linked, err = u.client.checkReleaseLink(ctx, job)
			if err == nil && !linked {
				err = u.client.addReleaseLink(ctx, job)
			}
		} else {
			uploaded, err = u.client.publish(ctx, job, func(sent, total int64) {
				fyne.Do(func() {
					if u.cancel != nil && u.runID == id {
						u.progress.SetValue(float64(sent) / float64(total))
					}
				})
			})
		}
		fyne.Do(func() { u.finish(job, uploaded, err) })
	}()
}

func (u *uploadScreen) finish(job uploadJob, uploaded bool, err error) {
	u.cancel = nil
	u.submit.Enable()
	u.stop.Hide()
	u.progress.Hide()
	if err != nil {
		message := err.Error()
		if errors.Is(err, context.Canceled) {
			message = "Операция отменена"
		}
		if uploaded {
			job.token = ""
			u.pending = job
			u.retry.Show()
			message = "Файл загружен в реестр. Добавление ссылки не подтверждено. " + message
		}
		u.status.SetText(message)
		return
	}
	u.pending = uploadJob{}
	if job.releaseURL == "" {
		u.status.SetText("Файл загружен в реестр")
	} else {
		u.status.SetText("Файл загружен в реестр. Ссылка доступна в релизе")
	}
}

func (u *uploadScreen) promptReleaseURL() {
	entry := widget.NewEntry()
	entry.SetPlaceHolder("https://git.example.com/group/project/-/releases/1.0.0")
	form := dialog.NewForm("URL релиза GitLab", "Заполнить", "Отмена", []*widget.FormItem{
		widget.NewFormItem("URL", entry),
	}, func(ok bool) {
		if !ok {
			return
		}
		if err := u.fillFromReleaseURL(entry.Text); err != nil {
			dialog.ShowError(err, u.owner.window)
		}
	}, u.owner.window)
	form.Resize(fyne.NewSize(640, 200))
	form.Show()
}

func (u *uploadScreen) fillFromReleaseURL(value string) error {
	address, err := parseGitLabURL(value)
	if err != nil {
		return err
	}
	projectPath, tagPath, found := strings.Cut(address.EscapedPath(), "/-/releases/")
	tag, tagErr := url.PathUnescape(tagPath)
	if !found || tagErr != nil || tag == "" || strings.Contains(tagPath, "/") || tagPath == "permalink" {
		return errors.New("укажите URL страницы релиза с конкретным тегом")
	}
	base := address.Scheme + "://" + address.Host
	if existing, _ := parseGitLabURL(u.form.baseURL.Text); existing != nil && serverOrigin(address) == serverOrigin(existing) {
		prefix := strings.TrimRight(existing.EscapedPath(), "/")
		if strings.HasPrefix(projectPath, prefix+"/") {
			projectPath = strings.TrimPrefix(projectPath, prefix)
			base += prefix
		}
	}
	project, err := url.PathUnescape(strings.TrimPrefix(projectPath, "/"))
	if err != nil || !strings.Contains(project, "/") || strings.HasSuffix(project, "/") {
		return errors.New("в URL релиза отсутствует полный путь проекта")
	}
	u.form.baseURL.SetText(base)
	u.form.project.SetText(project)
	u.form.version.SetText(tag)
	u.form.tag.SetText(tag)
	return nil
}
