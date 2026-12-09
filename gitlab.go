package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const defaultUploadTemplate = "/api/v4/projects/{project}/packages/generic/{package}/{version}/{filename}"

var packageFilename = regexp.MustCompile(`^[a-zA-Z0-9._+~@/-]+$`)

type uploadJob struct {
	file       string
	packageURL string
	releaseURL string
	asset      releaseLink
	token      string
}

type releaseLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Path string `json:"direct_asset_path,omitempty"`
	Type string `json:"link_type,omitempty"`
}

func parseGitLabURL(value string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.Contains(value, "#") {
		return nil, errors.New("укажите HTTP(S)-адрес GitLab без учётных данных, параметров и фрагмента")
	}
	return u, nil
}

func serverOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func newUploadJob(fields uploadDefaults, token gitLabToken) (uploadJob, error) {
	base, err := parseGitLabURL(fields.BaseURL)
	if err != nil {
		return uploadJob{}, err
	}
	if token.Value == "" {
		return uploadJob{}, errors.New("выберите токен GitLab")
	}
	if token.Origin != serverOrigin(base) {
		return uploadJob{}, errors.New("выбранный токен предназначен для другого адреса GitLab")
	}
	if fields.Project == "" || fields.Package == "" || fields.Version == "" {
		return uploadJob{}, errors.New("укажите проект, имя пакета и версию")
	}
	if fields.LocalFile == "" {
		return uploadJob{}, errors.New("выберите локальный файл")
	}
	if fields.Filename == "" {
		fields.Filename = filepath.Base(fields.LocalFile)
	}
	filename, err := escapePackageFilename(fields.Filename)
	if err != nil {
		return uploadJob{}, err
	}
	baseURL := strings.TrimRight(base.String(), "/")
	template := fields.URLTemplate
	if template == "" {
		template = defaultUploadTemplate
	}
	expanded := strings.NewReplacer(
		"{base}", baseURL,
		"{project}", url.PathEscape(fields.Project),
		"{package}", url.PathEscape(fields.Package),
		"{version}", url.PathEscape(fields.Version),
		"{filename}", filename,
	).Replace(template)
	if strings.ContainsAny(expanded, "{}") {
		return uploadJob{}, errors.New("в шаблоне URL есть неизвестная переменная")
	}
	if !strings.Contains(expanded, "://") {
		expanded = baseURL + "/" + strings.TrimLeft(expanded, "/")
	}
	target, err := parseGitLabURL(expanded)
	if err != nil || serverOrigin(target) != serverOrigin(base) {
		return uploadJob{}, errors.New("шаблон должен давать URL на указанном сервере GitLab")
	}
	job := uploadJob{file: fields.LocalFile, packageURL: target.String(), token: token.Value}
	if fields.AddToRelease {
		tag := fields.ReleaseTag
		if tag == "" {
			tag = fields.Version
		}
		if fields.AssetName == "" {
			fields.AssetName = filepath.Base(fields.Filename)
		}
		job.releaseURL = baseURL + "/api/v4/projects/" + url.PathEscape(fields.Project) + "/releases/" + url.PathEscape(tag)
		job.asset = releaseLink{Name: fields.AssetName, URL: job.packageURL, Path: "/" + fields.Filename, Type: "package"}
	}
	return job, nil
}

func escapePackageFilename(value string) (string, error) {
	if !packageFilename.MatchString(value) || strings.Trim(value, "~@") != value {
		return "", errors.New("недопустимое имя файла в реестре GitLab")
	}
	parts := strings.Split(value, "/")
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("недопустимый путь файла в реестре GitLab")
		}
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/"), nil
}

type gitLabClient struct{ http *http.Client }

func newGitLabClient() gitLabClient {
	return gitLabClient{http: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type uploadProgress func(sent, total int64)

// publish reports whether GitLab confirmed the file upload, even if the link failed.
func (c gitLabClient) publish(ctx context.Context, job uploadJob, progress uploadProgress) (bool, error) {
	file, err := os.Open(job.file)
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("выберите обычный локальный файл")
	}
	var linked bool
	if job.releaseURL != "" {
		linked, err = c.checkReleaseLink(ctx, job)
		if err != nil {
			return false, err
		}
	}
	if err := c.upload(ctx, job, file, info.Size(), progress); err != nil {
		return false, err
	}
	if job.releaseURL != "" && !linked {
		return true, c.addReleaseLink(ctx, job)
	}
	return true, nil
}

func (c gitLabClient) upload(ctx context.Context, job uploadJob, file io.Reader, size int64, progress uploadProgress) error {
	var body io.Reader = http.NoBody
	if size > 0 {
		body = &progressReader{reader: io.LimitReader(file, size), total: size, onProgress: progress}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, job.packageURL, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	res, err := c.do(req, job.token, http.StatusCreated)
	if err != nil {
		return fmt.Errorf("загрузка файла: %w", err)
	}
	res.Body.Close()
	return nil
}

type progressReader struct {
	reader     io.Reader
	total      int64
	sent       int64
	last       time.Time
	onProgress uploadProgress
}

func (r *progressReader) Read(buffer []byte) (int, error) {
	n, err := r.reader.Read(buffer)
	r.sent += int64(n)
	if r.onProgress != nil && n > 0 && (r.sent == r.total || time.Since(r.last) >= 100*time.Millisecond) {
		r.last = time.Now()
		r.onProgress(r.sent, r.total)
	}
	return n, err
}

func (c gitLabClient) checkReleaseLink(ctx context.Context, job uploadJob) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, job.releaseURL, nil)
	if err != nil {
		return false, err
	}
	res, err := c.do(req, job.token, http.StatusOK)
	if err != nil {
		return false, fmt.Errorf("проверка релиза: %w", err)
	}
	defer res.Body.Close()
	var release struct {
		Assets struct {
			Links []releaseLink `json:"links"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&release); err != nil {
		return false, fmt.Errorf("чтение релиза: %w", err)
	}
	for _, link := range release.Assets.Links {
		if link.Name == job.asset.Name && link.URL == job.asset.URL {
			return true, nil
		}
		if link.Name == job.asset.Name || link.URL == job.asset.URL {
			return false, errors.New("в релизе уже есть другая ссылка с таким именем или URL")
		}
	}
	return false, nil
}

func (c gitLabClient) addReleaseLink(ctx context.Context, job uploadJob) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	form := url.Values{
		"name": {job.asset.Name}, "url": {job.asset.URL},
		"direct_asset_path": {job.asset.Path}, "link_type": {job.asset.Type},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.releaseURL+"/assets/links", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.do(req, job.token, http.StatusCreated)
	if err != nil {
		return fmt.Errorf("добавление ссылки: %w", err)
	}
	res.Body.Close()
	return nil
}

func (c gitLabClient) do(req *http.Request, token string, expectedStatus int) (*http.Response, error) {
	req.Header.Set("PRIVATE-TOKEN", token)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == expectedStatus {
		return res, nil
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, fmt.Errorf("GitLab вернул перенаправление HTTP %d. Проверьте базовый URL и шаблон", res.StatusCode)
	}
	var body struct {
		Message json.RawMessage `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body) == nil {
		for _, detail := range []json.RawMessage{body.Message, body.Error} {
			if len(detail) > 0 && string(detail) != "null" {
				var message string
				if json.Unmarshal(detail, &message) != nil {
					message = string(detail)
				}
				return nil, fmt.Errorf("GitLab HTTP %d: %s", res.StatusCode, strings.ReplaceAll(message, token, "[скрыто]"))
			}
		}
	}
	return nil, fmt.Errorf("GitLab HTTP %d", res.StatusCode)
}
