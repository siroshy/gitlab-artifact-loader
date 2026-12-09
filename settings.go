package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

func (d *desktop) tokenByName(name string) gitLabToken {
	for _, token := range d.store.tokens {
		if token.Name == name {
			return token
		}
	}
	return gitLabToken{}
}

func newSettingsScreen(d *desktop, upload *uploadScreen, defaults uploadDefaults) fyne.CanvasObject {
	form := newUploadForm(d.window, defaults, d.store.tokens)
	form.baseURL.OnChanged = func(string) { form.refreshTokens(d.store.tokens, form.token.Selected) }
	tokenList := widget.NewSelect(nil, nil)
	tokenList.PlaceHolder = "Выберите сохранённый токен"
	status := wrappedLabel("")
	edit := widget.NewButton("Изменить…", nil)
	remove := widget.NewButton("Удалить…", nil)
	tokenList.OnChanged = func(selected string) {
		if selected == "" {
			edit.Disable()
			remove.Disable()
		} else {
			edit.Enable()
			remove.Enable()
		}
	}
	refresh := func(oldName, newName string) {
		names := make([]string, 0, len(d.store.tokens))
		for _, token := range d.store.tokens {
			names = append(names, token.Name)
		}
		tokenList.SetOptions(names)
		tokenList.ClearSelected()
		tokenList.SetSelected(newName)
		defaultName := form.token.Selected
		if oldName != "" && defaultName == oldName {
			defaultName = newName
		}
		form.refreshTokens(d.store.tokens, defaultName)
		selected := upload.form.token.Selected
		if oldName != "" && selected == oldName {
			selected = newName
		}
		upload.refreshTokens(selected)
	}
	refresh("", "")
	add := widget.NewButton("Добавить…", func() {
		d.editToken(gitLabToken{}, form.baseURL.Text, refresh)
	})
	edit.OnTapped = func() { d.editToken(d.tokenByName(tokenList.Selected), "", refresh) }
	remove.OnTapped = func() {
		name := tokenList.Selected
		dialog.ShowConfirm("Удалить токен GitLab", fmt.Sprintf("Удалить сохранённый токен «%s»?", name), func(ok bool) {
			if !ok {
				return
			}
			tokens := slices.DeleteFunc(slices.Clone(d.store.tokens), func(token gitLabToken) bool { return token.Name == name })
			saved := d.store.disk.Defaults
			if saved.TokenName == name {
				saved.TokenName = ""
			}
			if err := d.store.save(saved, tokens); err != nil {
				dialog.ShowError(err, d.window)
				return
			}
			refresh(name, "")
		}, d.window)
	}
	save := widget.NewButton("Сохранить предзаполнение", func() {
		values := form.values()
		if values.BaseURL != "" {
			if _, err := parseGitLabURL(values.BaseURL); err != nil {
				status.SetText(err.Error())
				return
			}
		}
		if err := d.store.save(values, d.store.tokens); err != nil {
			status.SetText(err.Error())
			return
		}
		status.SetText("Предзаполнение сохранено")
	})
	save.Importance = widget.HighImportance
	apply := widget.NewButton("Применить к форме загрузки", func() {
		upload.form.fill(d.store.disk.Defaults, d.store.tokens)
		status.SetText("Сохранённые значения применены к форме загрузки")
	})
	mode := "мастер-пароль"
	if d.store.disk.Mode == keyringMode {
		mode = "системное хранилище"
	}
	return container.NewPadded(container.NewVScroll(container.NewVBox(
		widget.NewLabelWithStyle("Токены GitLab", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		wrappedLabel("Защита токенов — "+mode),
		container.NewBorder(nil, nil, nil, container.NewHBox(add, edit, remove), tokenList),
		widget.NewSeparator(),
		widget.NewLabelWithStyle("Предзаполнение формы", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		form.content, container.NewHBox(save, apply), status,
	)))
}

func (d *desktop) editToken(previous gitLabToken, baseURL string, onSave func(string, string)) {
	name, server, secret := widget.NewEntry(), widget.NewEntry(), widget.NewPasswordEntry()
	name.SetText(previous.Name)
	server.SetPlaceHolder("https://git.example.com")
	server.SetText(baseURL)
	title := "Добавить токен GitLab"
	if previous.Name != "" {
		title = "Изменить токен GitLab"
		server.SetText(previous.Origin)
		secret.SetPlaceHolder("Оставьте пустым, чтобы сохранить токен")
	}
	status := wrappedLabel("")
	form := widget.NewForm(
		widget.NewFormItem("Название", name),
		widget.NewFormItem("Сервер GitLab", server),
		widget.NewFormItem("Токен", secret),
	)
	var popup *dialog.CustomDialog
	submit := widget.NewButton("Сохранить", func() {
		token, err := d.updatedToken(previous, name.Text, server.Text, secret.Text)
		if err == nil {
			err = d.saveToken(previous.Name, token)
		}
		if err != nil {
			status.SetText(err.Error())
			return
		}
		popup.Hide()
		onSave(previous.Name, token.Name)
	})
	submit.Importance = widget.HighImportance
	cancel := widget.NewButton("Отмена", func() { popup.Hide() })
	popup = dialog.NewCustomWithoutButtons(title, container.NewVBox(form, status, container.NewHBox(submit, cancel)), d.window)
	popup.SetOnClosed(func() { secret.SetText("") })
	popup.Resize(fyne.NewSize(570, 275))
	popup.Show()
}

func (d *desktop) updatedToken(previous gitLabToken, name, server, secret string) (gitLabToken, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return gitLabToken{}, errors.New("укажите название токена")
	}
	if name != previous.Name && d.tokenByName(name).Name != "" {
		return gitLabToken{}, errors.New("токен с таким названием уже существует")
	}
	address, err := parseGitLabURL(server)
	if err != nil {
		return gitLabToken{}, err
	}
	origin := serverOrigin(address)
	secret = strings.TrimSpace(secret)
	if secret == "" && origin == previous.Origin {
		secret = previous.Value
	}
	if secret == "" || strings.IndexFunc(secret, func(r rune) bool { return r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return gitLabToken{}, errors.New("введите действительный токен GitLab")
	}
	return gitLabToken{Name: name, Origin: origin, Value: secret}, nil
}

func (d *desktop) saveToken(oldName string, token gitLabToken) error {
	tokens := slices.Clone(d.store.tokens)
	index := slices.IndexFunc(tokens, func(existing gitLabToken) bool { return existing.Name == oldName })
	if index < 0 {
		tokens = append(tokens, token)
	} else {
		tokens[index] = token
	}
	defaults := d.store.disk.Defaults
	if oldName != "" && defaults.TokenName == oldName {
		defaults.TokenName = token.Name
	}
	return d.store.save(defaults, tokens)
}
