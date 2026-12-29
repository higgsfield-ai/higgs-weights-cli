package main

import (
	"context"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strings"
)

const chunkSize int64 = 256 << 20

type entry struct {
	Index int    `json:"file_index"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Hash  string `json:"sha256"`
	ETag  string `json:"etag"`
}
type manifest struct {
	Step     int64   `json:"step"`
	Revision string  `json:"revision"`
	Count    int     `json:"file_count"`
	Bytes    int64   `json:"total_bytes"`
	Files    []entry `json:"files"`
}

var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var releaseID = regexp.MustCompile(`^[a-f0-9]{16,64}$`)

func exactRevision(s string) bool { return releaseID.MatchString(s) }

var strongTag = regexp.MustCompile(`^"[a-f0-9]{32}(-[1-9][0-9]*)?"$`)
var modelPath = regexp.MustCompile(`^(ckpt/[A-Za-z0-9._/-]+|README[.]md|LICENSE|NOTICE|THIRD_PARTY_LICENSES[.]md)$`)
var portablePath = regexp.MustCompile(`^[ -~]+$`)

func validPath(name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 4096 || !portablePath.MatchString(name) || strings.ContainsAny(name, `\%:`) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if len(part) > 255 || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || strings.EqualFold(part, ".higgs") {
			return false
		}
	}
	return true
}
func matches(patterns []string, name string) bool {
	for _, pattern := range patterns {
		ok, _ := path.Match(strings.ReplaceAll(pattern, "/", "\x01"), strings.ReplaceAll(name, "/", "\x01"))
		if ok {
			return true
		}
	}
	return false
}
func (m manifest) selected(o options) ([]entry, error) {
	if m.Step != chunkSize {
		return nil, integrity("Unsupported signing block size. Expected 256 MiB.")
	}
	if m.Count != len(m.Files) || m.Count == 0 || !exactRevision(m.Revision) {
		return nil, integrity("Invalid file count or revision.")
	}
	remaining := m.Bytes
	names := map[string]string{}
	files := map[string]bool{}
	found := make([]bool, len(o.paths))
	var selected []entry
	for _, file := range m.Files {
		if !modelPath.MatchString(file.Path) || !validPath(file.Path) || file.Size <= 0 || file.Size > 5<<40 || file.Size > remaining || !strongTag.MatchString(file.ETag) || !digestPattern.MatchString(file.Hash) {
			return nil, integrity("Invalid path, size, ETag or SHA-256 in tree.")
		}
		remaining -= file.Size
		for prefix := file.Path; prefix != "."; prefix = path.Dir(prefix) {
			key := strings.ToLower(prefix)
			original, exists := names[key]
			if exists && (original != prefix || files[key] || prefix == file.Path) {
				return nil, integrity("Conflicting file or directory names in tree.")
			}
			names[key] = prefix
		}
		files[strings.ToLower(file.Path)] = true
		include := len(o.paths) == 0 && (len(o.include) == 0 || matches(o.include, file.Path)) && !matches(o.exclude, file.Path)
		for i, requested := range o.paths {
			if requested == file.Path || strings.HasSuffix(requested, "/") && strings.HasPrefix(file.Path, requested) {
				found[i] = true
				include = true
			}
		}
		if include {
			selected = append(selected, file)
		}
	}
	if remaining != 0 {
		return nil, integrity("Tree total does not match file sizes.")
	}
	for _, present := range found {
		if !present {
			return nil, fail(6, "NOT_FOUND", "Requested file or directory missing.")
		}
	}
	if len(selected) == 0 {
		return nil, fail(6, "EMPTY_SELECTION", "No files match the selection.")
	}
	return selected, nil
}

func (c *apiClient) tree(ctx context.Context, o options, pinned string) (manifest, error) {
	if !o.consumerGPU && pinned == consumerRevision && o.revision == "" {
		return manifest{}, invalid("This directory contains Magi-2 Local (INT4). Use magi-2-local or select another --local-dir.")
	}
	revision := o.revision
	if revision == "" {
		revision = pinned
	}
	if revision == "" {
		revision = "main"
	}
	if pinned != "" && revision != "main" && revision != pinned {
		return manifest{}, invalid("Different revision pinned. Select another --local-dir.")
	}
	var m manifest
	_, err := c.request(ctx, "GET", "/tree/"+url.PathEscape(revision), nil, 200, &m)
	if err != nil {
		return m, err
	}
	if revision != "main" && m.Revision != revision {
		return m, integrity("Unexpected tree revision.")
	}
	if pinned != "" && pinned != m.Revision {
		return m, invalid("main changed. Resume without --revision or use a new directory.")
	}
	for index := range m.Files {
		m.Files[index].Index = index
	}
	m.Files, err = m.selected(o)
	if err == nil {
		m.Count = len(m.Files)
		m.Bytes = 0
		for _, f := range m.Files {
			m.Bytes += f.Size
		}
	}
	return m, err
}
