package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A reviewer can attach images to a message: a screenshot pasted into the
// chat, or an image file picked or dropped there. The client sends each one's
// bytes with the message; the server keeps it in the chat's working
// directory, under ImagesDir, named by its content, and the message's meta
// lists it (StoredImage), so clients can show it in the conversation again.
//
// The agent gets each one twice over: the prompt says where it is in the
// working directory, where any agent can read it with its own tools, and a
// backend that can hand the agent an image along with the prompt does —
// Claude Code always (claude.go), an ACP agent when it says it takes images
// (acp.go). A fork copies its original's images, so the history it carries
// can name them.

// Image is a picture the reviewer attached to a message, as a client sends it.
type Image struct {
	// Name is what the reviewer called it: the file's name, or empty for an
	// image pasted from the clipboard.
	Name string
	Data []byte
}

// StoredImage is an image a message attached, as the message's meta lists it.
type StoredImage struct {
	// File is where the image is in the chat's working directory:
	// "images/<hash>.png".
	File string `json:"file"`
	// Name is what the reviewer called it; empty for one pasted.
	Name     string `json:"name,omitempty"`
	MIMEType string `json:"mime_type"`
	Size     int64  `json:"size"`
}

// ImagesDir is the directory of a chat's working directory its images go in.
const ImagesDir = "images"

// The most a message can attach.
const (
	MaxImages      = 10
	MaxImageBytes  = 20 << 20
	MaxImagesBytes = 40 << 20
)

// imageTypes are the kinds of image a message can attach, each with the
// extension its file is given: the ones the models read.
var imageTypes = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

// imageFile is the form of a StoredImage's File.
var imageFile = regexp.MustCompile(`^` + ImagesDir + `/[0-9a-f]{16,64}\.(png|jpg|gif|webp)$`)

// ErrBadImageFile is GetChatImage's answer for a name that isn't an image of
// the chat's.
var ErrBadImageFile = errors.New("that isn't one of the chat's images")

// imageLabel names the image at index i for a message about it.
func imageLabel(i int, img Image) string {
	if name := cleanImageName(img.Name); name != "" {
		return name
	}
	return fmt.Sprintf("Image %d", i+1)
}

// cleanImageName is a file name as a message's meta keeps it: its last part
// only, on one line, no longer than 120 characters.
func cleanImageName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(strings.TrimSpace(name))
	if name == "." || name == "/" {
		return ""
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)
	name = strings.Join(strings.Fields(name), " ")
	if utf8.RuneCountInString(name) > 120 {
		name = string([]rune(name)[:120])
	}
	return name
}

// imageType is the MIME type of an image's bytes, by what they hold rather
// than what the client said; "" when it isn't one a message can attach.
func imageType(data []byte) string {
	mime := http.DetectContentType(data)
	if _, ok := imageTypes[mime]; ok {
		return mime
	}
	return ""
}

// checkImages says why a message can't attach images, if it can't: too
// many, too big, empty, or not a kind of image the models read.
func checkImages(images []Image) error {
	if len(images) > MaxImages {
		return fmt.Errorf("a message can attach at most %d images", MaxImages)
	}
	total := 0
	for i, img := range images {
		label := imageLabel(i, img)
		switch {
		case len(img.Data) == 0:
			return fmt.Errorf("%s is empty", label)
		case len(img.Data) > MaxImageBytes:
			return fmt.Errorf("%s is %s; an image can be at most %s", label, byteSize(len(img.Data)), byteSize(MaxImageBytes))
		case imageType(img.Data) == "":
			return fmt.Errorf("%s isn't a PNG, JPEG, GIF or WebP image", label)
		}
		total += len(img.Data)
	}
	if total > MaxImagesBytes {
		return fmt.Errorf("the images come to %s; a message's can come to at most %s", byteSize(total), byteSize(MaxImagesBytes))
	}
	return nil
}

// byteSize is n bytes for a person: "12 MB", "20.1 MB", "340 KB". It rounds up
// to a tenth, so a size just over a limit never reads as the limit itself.
func byteSize(n int) string {
	unit, name := 0, ""
	switch {
	case n >= 1<<20:
		unit, name = 1<<20, "MB"
	case n >= 1<<10:
		unit, name = 1<<10, "KB"
	default:
		return fmt.Sprintf("%d bytes", n)
	}
	tenths := (n*10 + unit - 1) / unit
	if tenths%10 == 0 {
		return fmt.Sprintf("%d %s", tenths/10, name)
	}
	return fmt.Sprintf("%d.%d %s", tenths/10, tenths%10, name)
}

// saveImages writes images into the chat working directory dir, under
// ImagesDir, each named by its content (the same image twice is one file),
// and returns them as a message's meta lists them. They must have passed
// checkImages.
func saveImages(dir string, images []Image) ([]StoredImage, error) {
	if len(images) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, ImagesDir), 0o755); err != nil {
		return nil, err
	}
	stored := make([]StoredImage, 0, len(images))
	for _, img := range images {
		mime := imageType(img.Data)
		sum := sha256.Sum256(img.Data)
		file := ImagesDir + "/" + hex.EncodeToString(sum[:16]) + imageTypes[mime]
		target := filepath.Join(dir, filepath.FromSlash(file))
		if _, err := os.Stat(target); err != nil {
			tmp, err := os.CreateTemp(filepath.Dir(target), ".image-*")
			if err != nil {
				return nil, err
			}
			_, werr := tmp.Write(img.Data)
			cerr := tmp.Close()
			if err := errors.Join(werr, cerr); err != nil {
				os.Remove(tmp.Name())
				return nil, err
			}
			if err := os.Rename(tmp.Name(), target); err != nil {
				os.Remove(tmp.Name())
				return nil, err
			}
		}
		stored = append(stored, StoredImage{File: file, Name: cleanImageName(img.Name), MIMEType: mime, Size: int64(len(img.Data))})
	}
	return stored, nil
}

// copyImages copies chat working directory from's images into to's, for a
// fork, whose copied messages name them.
func copyImages(from, to string) error {
	src := filepath.Join(from, ImagesDir)
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	dst := filepath.Join(to, ImagesDir)
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	return os.CopyFS(dst, os.DirFS(src))
}

// MessageImages are the images a message's meta lists, nil for none.
func MessageImages(meta string) []StoredImage {
	if meta == "" {
		return nil
	}
	var m struct {
		Images []StoredImage `json:"images"`
	}
	if json.Unmarshal([]byte(meta), &m) != nil {
		return nil
	}
	var out []StoredImage
	for _, img := range m.Images {
		if imageFile.MatchString(img.File) {
			out = append(out, img)
		}
	}
	return out
}

// imageFiles are images' files, for a sentence: "images/a.png and images/b.png".
func imageFiles(images []StoredImage) string {
	files := make([]string, len(images))
	for i, img := range images {
		files[i] = img.File
	}
	switch len(files) {
	case 0:
		return ""
	case 1:
		return files[0]
	}
	return strings.Join(files[:len(files)-1], ", ") + " and " + files[len(files)-1]
}

// withImageNote is the reviewer's message as the agent is given it: with a
// line saying it attached images, which come with it, and where they are, for
// an agent that is given a link to each rather than the image to read it with
// its own tools.
func withImageNote(message string, images []StoredImage) string {
	message = strings.TrimSpace(message)
	if len(images) == 0 {
		return message
	}
	note := "(The reviewer attached an image, which comes with this message; it is also in your working directory, as " + imageFiles(images) + ".)"
	if len(images) > 1 {
		note = fmt.Sprintf("(The reviewer attached %d images, which come with this message; they are also in your working directory, as %s.)", len(images), imageFiles(images))
	}
	if message == "" {
		return note
	}
	return message + "\n\n" + note
}

// imagesTitle is the title of a chat whose first message is images alone.
func imagesTitle(images []Image) string {
	if len(images) == 1 {
		if name := cleanImageName(images[0].Name); name != "" {
			return titleFor("Image: " + name)
		}
		return "An image"
	}
	return fmt.Sprintf("%d images", len(images))
}

// turnImages are a turn's images, in the chat working directory dir.
func turnImages(dir string, images []StoredImage) []TurnImage {
	if len(images) == 0 {
		return nil
	}
	out := make([]TurnImage, len(images))
	for i, img := range images {
		out[i] = TurnImage{Path: filepath.Join(dir, filepath.FromSlash(img.File)), MIMEType: img.MIMEType, Name: img.Name}
	}
	return out
}

// ImageFile is where chat id's image file (a StoredImage's File) is kept, in
// the directory the manager keeps the chat's images in, whether or not it is
// still there.
func (m *Manager) ImageFile(id, file string) (string, error) {
	if m.Dir == nil {
		return "", fmt.Errorf("no directory is configured for chats")
	}
	root, err := m.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, id, filepath.FromSlash(file)), nil
}

// ImagePath is where chat id's image file (a StoredImage's File) is, and its
// MIME type, for a client to show it.
func (m *Manager) ImagePath(id, file string) (string, string, error) {
	if !imageFile.MatchString(file) {
		return "", "", ErrBadImageFile
	}
	store, err := m.store()
	if err != nil {
		return "", "", err
	}
	if _, ok, err := store.GetChatSession(id); err != nil {
		return "", "", err
	} else if !ok {
		return "", "", ErrNotFound
	}
	p, err := m.ImageFile(id, file)
	if err != nil {
		return "", "", err
	}
	if _, err := os.Stat(p); err != nil {
		return "", "", fmt.Errorf("the image is gone from the chat's working directory")
	}
	mime := "application/octet-stream"
	for t, ext := range imageTypes {
		if strings.HasSuffix(file, ext) {
			mime = t
		}
	}
	return p, mime, nil
}
