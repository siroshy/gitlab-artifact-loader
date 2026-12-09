package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

type desktop struct {
	window  fyne.Window
	store   *configStore
	startup sync.WaitGroup
}

func main() {
	a := app.NewWithID("org.gitlab-artifact-loader.app")
	w := a.NewWindow("GitLab Artifact Loader")
	w.Resize(fyne.NewSize(820, 720))
	home, err := os.UserHomeDir()
	if err != nil {
		w.SetContent(container.NewPadded(wrappedLabel(err.Error())))
		w.ShowAndRun()
		return
	}
	store, err := openConfig(filepath.Join(home, ".gal"))
	if err != nil {
		w.SetContent(container.NewPadded(wrappedLabel("Не удалось открыть хранилище. " + err.Error())))
		w.ShowAndRun()
		return
	}
	defer store.close()
	d := &desktop{window: w, store: store}
	if store.disk.Version == 0 {
		d.showSetup()
	} else {
		d.showUnlock()
	}
	w.ShowAndRun()
	d.startup.Wait()
}

func wrappedLabel(text string) *widget.Label {
	label := widget.NewLabel(text)
	label.Wrapping = fyne.TextWrapWord
	return label
}

func (d *desktop) showSetup() {
	const keyringLabel = "Системное хранилище"
	const passwordLabel = "Мастер-пароль"
	mode := widget.NewRadioGroup([]string{keyringLabel, passwordLabel}, nil)
	password := widget.NewPasswordEntry()
	confirmation := widget.NewPasswordEntry()
	passwordForm := widget.NewForm(
		widget.NewFormItem("Мастер-пароль", password),
		widget.NewFormItem("Повторите пароль", confirmation),
	)
	password.SetPlaceHolder("Минимум 12 символов")
	mode.OnChanged = func(value string) {
		if value == passwordLabel {
			passwordForm.Show()
		} else {
			passwordForm.Hide()
		}
	}
	mode.SetSelected(keyringLabel)
	status := wrappedLabel("")
	submit := widget.NewButton("Создать хранилище", nil)
	submit.Importance = widget.HighImportance
	submit.OnTapped = func() {
		selected, secret := keyringMode, ""
		if mode.Selected == passwordLabel {
			selected, secret = passwordMode, password.Text
			if err := validateMasterPassword(secret, confirmation.Text); err != nil {
				status.SetText(err.Error())
				return
			}
		}
		mode.Disable()
		password.Disable()
		confirmation.Disable()
		password.SetText("")
		confirmation.SetText("")
		d.runStartup(submit, status, "Создаём хранилище…", func() error {
			return d.store.initialize(selected, secret)
		}, func() {
			mode.Enable()
			password.Enable()
			confirmation.Enable()
		})
	}
	d.window.SetContent(container.NewPadded(container.NewVBox(
		widget.NewLabelWithStyle("Защита токенов GitLab", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		wrappedLabel("Выберите, как открывать хранилище токенов. Мастер-пароль можно использовать без доступа к системному хранилищу."),
		mode, passwordForm, container.NewHBox(submit), status,
	)))
}

func validateMasterPassword(password, confirmation string) error {
	if utf8.RuneCountInString(password) < 12 {
		return errors.New("мастер-пароль должен содержать минимум 12 символов")
	}
	if password != confirmation {
		return errors.New("введённые пароли не совпадают")
	}
	return nil
}

func (d *desktop) showUnlock() {
	status := wrappedLabel("")
	submit := widget.NewButton("Открыть хранилище", nil)
	submit.Importance = widget.HighImportance
	if d.store.disk.Mode == passwordMode {
		password := widget.NewPasswordEntry()
		password.SetPlaceHolder("Мастер-пароль")
		submit.OnTapped = func() {
			secret := password.Text
			if secret == "" {
				status.SetText("Введите мастер-пароль")
				return
			}
			password.Disable()
			password.SetText("")
			d.runStartup(submit, status, "Открываем хранилище…", func() error {
				return d.store.unlock(secret)
			}, func() {
				password.Enable()
				d.window.Canvas().Focus(password)
			})
		}
		password.OnSubmitted = func(string) { submit.OnTapped() }
		d.window.SetContent(container.NewPadded(container.NewVBox(password, container.NewHBox(submit), status)))
		d.window.Canvas().Focus(password)
		return
	}
	submit.SetText("Повторить подключение")
	submit.OnTapped = func() {
		d.runStartup(submit, status, "Получаем ключ из системного хранилища…", func() error {
			return d.store.unlock("")
		}, nil)
	}
	d.window.SetContent(container.NewPadded(container.NewVBox(status, container.NewHBox(submit))))
	submit.OnTapped()
}

func (d *desktop) runStartup(button *widget.Button, status *widget.Label, message string, action func() error, onError func()) {
	button.Disable()
	status.SetText(message)
	d.startup.Add(1)
	go func() {
		defer d.startup.Done()
		err := action()
		fyne.Do(func() {
			if err == nil {
				d.showMain()
				return
			}
			status.SetText(err.Error())
			button.Enable()
			if onError != nil {
				onError()
			}
		})
	}()
}

func (d *desktop) showMain() {
	defaults := d.store.disk.Defaults
	upload := newUploadScreen(d, defaults)
	settings := newSettingsScreen(d, upload, defaults)
	d.window.SetOnClosed(func() {
		if upload.cancel != nil {
			upload.cancel()
		}
	})
	d.window.SetContent(container.NewAppTabs(
		container.NewTabItem("Загрузка", upload.content),
		container.NewTabItem("Настройки", settings),
	))
}
