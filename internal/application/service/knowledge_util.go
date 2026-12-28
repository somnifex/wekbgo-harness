package service

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	werrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/types"
	secutils "github.com/somnifex/wekbgo/internal/utils"
)

// unknownFileType is returned by getFileType when a name carries no extension.
const unknownFileType = "unknown"

// dataTableFileExtensions are the spreadsheet formats that get an extra
// table-summary task after their document-process task.
var dataTableFileExtensions = map[string]struct{}{
	"csv": {}, "xlsx": {}, "xls": {},
}

// normalizeFileExtension delegates to the shared helper; kept so the many
// package-private call sites stay untouched.
func normalizeFileExtension(ext string) string {
	return secutils.NormalizeImportExtension(ext)
}

// isSupportedImportExtension delegates to the shared set in internal/utils so
// data source connectors filter on the same extensions as direct upload and
// URL import. The "unknown" sentinel from getFileType is not in the set.
func isSupportedImportExtension(ext string) bool {
	return secutils.IsSupportedImportExtension(ext)
}

// isValidFileType checks if a filename's extension is supported for import.
func isValidFileType(filename string) bool {
	return isSupportedImportExtension(getFileType(filename))
}

func tableFileType(doc *types.Knowledge) string {
	if ext := normalizeFileExtension(doc.FileType); ext != "" {
		return ext
	}
	return getFileType(doc.FileName)
}

// isDataTableFileType reports whether an extension is a spreadsheet format.
func isDataTableFileType(ext string) bool {
	_, ok := dataTableFileExtensions[normalizeFileExtension(ext)]
	return ok
}

// validateImportFileType applies the extension constraints shared by every
// file import path and reports a user-facing reason when one is violated.
func validateImportFileType(fileType string) error {
	fileType = normalizeFileExtension(fileType)
	if fileType == "" || fileType == unknownFileType {
		return werrors.NewBadRequestError("无法确定文件类型")
	}
	if IsVideoType(fileType) {
		return werrors.NewBadRequestError("暂不支持上传视频文件")
	}
	if !isSupportedImportExtension(fileType) {
		return werrors.NewBadRequestError(fmt.Sprintf("不支持的文件类型: %s", fileType))
	}
	return nil
}

// getFileType extracts the file extension from a filename
func getFileType(filename string) string {
	ext := strings.Split(filename, ".")
	if len(ext) < 2 {
		return unknownFileType
	}
	return ext[len(ext)-1]
}

// isValidURL verifies if a URL is valid
// isValidURL 检查URL是否有效
func isValidURL(url string) bool {
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		return true
	}
	return false
}

// readMultipartFileContent reads the full upload payload. Each Open() returns a
// fresh reader, so callers that hash or SaveFile later open again themselves.
func readMultipartFileContent(file *multipart.FileHeader) ([]byte, error) {
	f, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// ValidateJSONUploadContent rejects malformed .json uploads before they are
// stored and queued. Shares the same validity gate as the simple JSON reader.
// Call this from HTTP upload / replace handlers only — CreateKnowledgeFromFile
// itself must not, so datasource sync and IM can still create a knowledge row
// that fails in async parse (delete-then-create must not leave a gap).
func ValidateJSONUploadContent(fileName string, file *multipart.FileHeader) error {
	if normalizeFileExtension(getFileType(fileName)) != "json" {
		return nil
	}
	data, err := readMultipartFileContent(file)
	if err != nil {
		return err
	}
	// The upload queue shows this message verbatim, so localize it here rather
	// than in docparser, whose error text is shared with the async JSON reader.
	switch err := docparser.ValidateJSONContent(data); {
	case err == nil:
		return nil
	case errors.Is(err, docparser.ErrEmptyJSONContent):
		return werrors.NewBadRequestError("JSON 文件内容为空")
	case errors.Is(err, docparser.ErrInvalidJSONContent):
		return werrors.NewBadRequestError("JSON 文件内容无效，请检查格式")
	default:
		return werrors.NewBadRequestError(err.Error())
	}
}

// calculateFileHash calculates MD5 hash of a file
func calculateFileHash(file *multipart.FileHeader) (string, error) {
	f, err := file.Open()
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	// Reset file pointer for subsequent operations
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func calculateStr(strList ...string) string {
	h := md5.New()
	input := strings.Join(strList, "")
	h.Write([]byte(input))
	return hex.EncodeToString(h.Sum(nil))
}

func IsImageType(fileType string) bool {
	switch strings.ToLower(fileType) {
	case "jpg", "jpeg", "png", "gif", "webp", "bmp", "svg", "tiff":
		return true
	default:
		return false
	}
}

// IsAudioType checks if a file type is an audio format
func IsAudioType(fileType string) bool {
	switch strings.ToLower(fileType) {
	case "mp3", "wav", "m4a", "flac", "ogg":
		return true
	default:
		return false
	}
}

// IsVideoType checks if a file type is a video format
func IsVideoType(fileType string) bool {
	switch strings.ToLower(fileType) {
	case "mp4", "mov", "avi", "mkv", "webm", "wmv", "flv":
		return true
	default:
		return false
	}
}

// downloadFileFromURL downloads a remote file to a temp file and returns its binary content.
// payloadFileName and payloadFileType are in/out pointers: if they point to an empty string,
// the function resolves the value from Content-Disposition / URL path and writes it back.
// It does NOT perform SSRF validation — callers are responsible for that.
func downloadFileFromURL(ctx context.Context, fileURL string, payloadFileName, payloadFileType *string) ([]byte, error) {
	httpClient := secutils.NewSSRFSafeHTTPClient(secutils.SSRFSafeHTTPClientConfig{
		Timeout:      60 * time.Second,
		MaxRedirects: 10,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for file URL: %w", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to download file from URL: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("remote server returned status %d", resp.StatusCode)
	}

	// Reject oversized files early via Content-Length. The cap follows
	// MAX_FILE_URL_SIZE_MB (default 10, capped at MAX_FILE_SIZE_MB) (#3171).
	maxFileURLSize := secutils.GetMaxFileURLSize()
	if contentLength := resp.ContentLength; contentLength > maxFileURLSize {
		return nil, fmt.Errorf("file size %d bytes exceeds URL import limit of %d bytes (MAX_FILE_URL_SIZE_MB)", contentLength, maxFileURLSize)
	}

	// Resolve fileName: payload > Content-Disposition > URL path
	if *payloadFileName == "" {
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			*payloadFileName = extractFileNameFromContentDisposition(cd)
		}
	}
	if *payloadFileName == "" {
		*payloadFileName = extractFileNameFromURL(fileURL)
	}
	if *payloadFileType == "" && *payloadFileName != "" {
		*payloadFileType = getFileType(*payloadFileName)
	}

	// Stream response body into a temp file, capped at maxFileURLSize
	tmpFile, err := os.CreateTemp("", "wekbgo-fileurl-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	limiter := &io.LimitedReader{R: resp.Body, N: maxFileURLSize + 1}
	written, err := io.Copy(tmpFile, limiter)
	tmpFile.Close()
	if err != nil {
		return nil, fmt.Errorf("failed to write temp file: %w", err)
	}
	if written > maxFileURLSize {
		return nil, fmt.Errorf("file size exceeds URL import limit of %d bytes (MAX_FILE_URL_SIZE_MB)", maxFileURLSize)
	}

	contentBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read temp file: %w", err)
	}

	return contentBytes, nil
}
