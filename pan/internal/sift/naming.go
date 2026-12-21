package sift

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"pandl/internal/fsutil"
)

// Presets and custom rules use the same renderer. Only the final literal stem
// goes into the queue; the downloader never receives user-defined expressions.
var filenameRules = map[string]string{
	"title":          "{title}",
	"title_quality":  "{title} [{quality}]",
	"title_id":       "{title} [{id}]",
	"uploader_title": "{uploader} - {title}",
}
var folderRules = map[string]string{"none": "", "platform": "{platform}", "platform_uploader": "{platform}/{uploader}"}
var nameToken = regexp.MustCompile(`\{(title|platform|uploader|id|quality|date|type)\}`)
var emptyGroup = regexp.MustCompile(`\[\s*\]|\(\s*\)|【\s*】|（\s*）`)
var extraSeparator = regexp.MustCompile(`([-_·.])(?:\s*[-_·.])+`)
var safeMediaID = regexp.MustCompile(`^[\pL\pN_.-]+$`)

func (s Settings) namingRules() (string, string, error) {
	file, folder := filenameRules[s.FilenameTemplate], folderRules[s.Subfolder]
	if s.FilenameTemplate == "custom" {
		file = strings.TrimSpace(s.CustomFilename)
	}
	if s.Subfolder == "custom" {
		folder = strings.TrimSpace(s.CustomSubfolder)
	}
	if file == "" || (folder == "" && s.Subfolder != "none") {
		return "", "", errors.New("模板不能为空 / Enter a template")
	}
	if strings.Contains(file, "/") || strings.Count(folder, "/") > 2 {
		return "", "", errors.New("文件名不能含路径，子目录最多三级 / No paths in filenames, up to three folders")
	}
	parts := []string{file}
	if folder != "" {
		parts = append(parts, strings.Split(folder, "/")...)
	}
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" || p == "." || p == ".." || len(p) > 512 || strings.ContainsAny(p, "\\:<>\"|?*\x00\r\n") {
			return "", "", errors.New("请使用相对目录，检查空层级、非法字符和长度 / Check relative path, empty levels, invalid characters and length")
		}
		if strings.ContainsAny(nameToken.ReplaceAllString(p, ""), "{}") {
			return "", "", errors.New("变量未知或花括号不匹配 / Unknown variable or unmatched braces")
		}
	}
	return file, folder, nil
}

type mediaName struct{ Folder, Package, Stem string }

func planMediaName(s Settings, v *ParsedVideo, kind, quality string, now time.Time) (mediaName, error) {
	file, folder, err := s.namingRules()
	if err != nil {
		return mediaName{}, err
	}
	_, id, _ := strings.Cut(v.VKey, ":")
	if !safeMediaID.MatchString(id) || id == v.VideoID {
		id = ""
	}
	values := map[string]string{"title": v.Title, "platform": v.Platform, "uploader": v.Uploader, "id": id, "quality": quality, "date": now.Format(time.DateOnly), "type": kind}
	render := func(pattern string) string {
		missing := false
		value := nameToken.ReplaceAllStringFunc(pattern, func(token string) string {
			val := strings.TrimSpace(values[token[1:len(token)-1]])
			if val == "" {
				missing = true
				return ""
			}
			return fsutil.SanitizeName(val)
		})
		if missing {
			value = emptyGroup.ReplaceAllString(value, "")
			value = strings.Trim(extraSeparator.ReplaceAllString(value, "$1"), " -_·.")
		}
		value = strings.Join(strings.Fields(value), " ")
		if value == "" {
			return ""
		}
		// Windows reserves device names even with more than one suffix.
		name := fsutil.SanitizeName(value)
		base, _, _ := strings.Cut(name, ".")
		if base != "" && fsutil.SanitizeName(base) == "_"+base {
			name = fsutil.SanitizeName("_" + name)
		}
		return name
	}
	var dirs []string
	for _, p := range strings.Split(folder, "/") {
		if part := render(p); part != "" {
			dirs = append(dirs, part)
		}
	}
	stem := render(file)
	if stem == "" {
		stem = fsutil.SanitizeName(firstNonEmpty(v.Title, "media"))
	}
	return mediaName{filepath.Join(dirs...), fsutil.BuildPackageDirName(firstNonEmpty(v.Platform, "媒体"), kind, v.Title), stem}, nil
}

func (n mediaName) create(root string) (string, error) {
	if err := os.MkdirAll(root, 0755); err != nil {
		return "", err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if n.Folder != "" {
		if err := dir.MkdirAll(n.Folder, 0755); err != nil {
			return "", err
		}
	}
	for i := 1; ; i++ {
		name := n.Package
		if i > 1 {
			name = fmt.Sprintf("%s (%d)", name, i)
		}
		rel := filepath.Join(n.Folder, name)
		err := dir.Mkdir(rel, 0755)
		if err == nil {
			return filepath.Join(root, rel), nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
}

func (s Settings) PreviewName() (string, error) {
	v := &ParsedVideo{Title: "夜景测试", Platform: "B站", Uploader: "光影实验室", VKey: "Bilibili:BV1Example"}
	n, err := planMediaName(s, v, "视频", "1080p", time.Now())
	if err != nil {
		return "", err
	}
	return filepath.Join(s.DownloadDir, n.Folder, n.Package, n.Stem+".mp4"), nil
}

func literalOutput(path string) string { return strings.ReplaceAll(path, "%", "%%") }

func validPackageDir(root, rel string) bool {
	d, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer d.Close()
	info, err := d.Lstat(rel)
	return err == nil && info.IsDir()
}
