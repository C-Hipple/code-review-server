package chat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crs/config"
)

// The smallest images of each kind a message can attach, as their bytes
// begin: enough for the server to tell what they are.
var (
	testPNG  = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{1}, 32)...)
	testJPEG = append([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"), bytes.Repeat([]byte{2}, 32)...)
	testGIF  = append([]byte("GIF89a"), bytes.Repeat([]byte{3}, 32)...)
	testWebP = append([]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{4}, 32)...)
)

// stdinMessage is a stream-json user message, as the fake claude read it.
type stdinMessage struct {
	Type    string `json:"type"`
	Message struct {
		Role    string `json:"role"`
		Content []struct {
			Type   string `json:"type"`
			Text   string `json:"text"`
			Source struct {
				Type      string `json:"type"`
				MediaType string `json:"media_type"`
				Data      string `json:"data"`
			} `json:"source"`
		} `json:"content"`
	} `json:"message"`
}

func readStdinMessage(t *testing.T, run fakeRun) stdinMessage {
	t.Helper()
	if run.flag("--input-format") != "stream-json" {
		t.Fatalf("a turn with images should send a stream-json message: %q", run.Args)
	}
	var m stdinMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(run.Stdin)), &m); err != nil {
		t.Fatalf("stdin isn't one stream-json message: %v\n%s", err, run.Stdin)
	}
	return m
}

func TestImagesGoToClaudeWithTheMessage(t *testing.T) {
	h := newHarness(t, "ok")
	session, err := h.m.Start(context.Background(), StartRequest{
		Owner: "acme", Repo: "widgets", Number: 42, Message: "Why does the button look like this?",
		Images: []Image{{Name: "/Users/me/Desktop/Screen Shot.png", Data: testPNG}, {Data: testJPEG}},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	h.waitIdle(t, session.ID)

	v := h.view(t, session.ID)
	images := MessageImages(v.Messages[0].Meta)
	if len(images) != 2 {
		t.Fatalf("the message should list its two images, meta %q", v.Messages[0].Meta)
	}
	if images[0].Name != "Screen Shot.png" || images[0].MIMEType != "image/png" || images[0].Size != int64(len(testPNG)) ||
		!strings.HasPrefix(images[0].File, "images/") || !strings.HasSuffix(images[0].File, ".png") {
		t.Errorf("first image = %+v", images[0])
	}
	if images[1].Name != "" || images[1].MIMEType != "image/jpeg" || !strings.HasSuffix(images[1].File, ".jpg") {
		t.Errorf("a pasted image has no name: %+v", images[1])
	}
	if !strings.Contains(v.Messages[0].Meta, `"head_sha"`) {
		t.Errorf("the first message still records the PR it attached: %q", v.Messages[0].Meta)
	}
	workDir := filepath.Join(h.dir, session.ID)
	for i, want := range [][]byte{testPNG, testJPEG} {
		if data, err := os.ReadFile(filepath.Join(workDir, images[i].File)); err != nil || !bytes.Equal(data, want) {
			t.Errorf("%s = %v, %v", images[i].File, data, err)
		}
	}

	m := readStdinMessage(t, h.runs()[0])
	if m.Type != "user" || m.Message.Role != "user" || len(m.Message.Content) != 3 {
		t.Fatalf("the message should be its text and two images: %+v", m)
	}
	text := m.Message.Content[0].Text
	note := "(The reviewer attached 2 images, which come with this message; they are also in your working directory, as " + images[0].File + " and " + images[1].File + ".)"
	if !strings.Contains(text, "Why does the button look like this?\n\n"+note) || !strings.Contains(text, "+func Greet() {}") {
		t.Errorf("the text should be the opening prompt, the question saying where its images are:\n%s", text)
	}
	for i, want := range []struct {
		mime string
		data []byte
	}{{"image/png", testPNG}, {"image/jpeg", testJPEG}} {
		block := m.Message.Content[i+1]
		if block.Type != "image" || block.Source.Type != "base64" || block.Source.MediaType != want.mime ||
			block.Source.Data != base64.StdEncoding.EncodeToString(want.data) {
			t.Errorf("image block %d = %+v", i, block)
		}
	}

	// A message of images alone continues the chat; one without any sends
	// the plain prompt again.
	if err := h.m.Send(context.Background(), session.ID, "", Image{Data: testGIF}); err != nil {
		t.Fatalf("Send with an image alone: %v", err)
	}
	h.waitIdle(t, session.ID)
	if err := h.m.Send(context.Background(), session.ID, "Thanks"); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, session.ID)
	runs := h.runs()
	if len(runs) != 3 {
		t.Fatalf("expected three runs, got %d", len(runs))
	}
	second := readStdinMessage(t, runs[1])
	if runs[1].flag("--resume") == "" || len(second.Message.Content) != 2 ||
		!strings.HasPrefix(second.Message.Content[0].Text, "(The reviewer attached an image, which comes with this message; it is also in your working directory, as images/") ||
		second.Message.Content[1].Source.MediaType != "image/gif" {
		t.Errorf("a resumed turn of an image alone: %q %+v", runs[1].Args, second)
	}
	if runs[2].flag("--input-format") != "" || runs[2].Stdin != "Thanks" {
		t.Errorf("a turn without images sends its text as it is: %q %q", runs[2].Args, runs[2].Stdin)
	}
	if v := h.view(t, session.ID); v.Messages[3].Content != "" || len(MessageImages(v.Messages[3].Meta)) != 1 ||
		strings.Contains(v.Messages[3].Meta, "head_sha") {
		t.Errorf("the image-only message = %+v", v.Messages[3])
	}
}

func TestAChatOfImagesAloneIsTitledByThem(t *testing.T) {
	h := newHarness(t, "ok")
	for _, c := range []struct {
		images []Image
		want   string
	}{
		{[]Image{{Name: "login.png", Data: testPNG}}, "Image: login.png"},
		{[]Image{{Data: testPNG}}, "An image"},
		{[]Image{{Data: testPNG}, {Data: testWebP}}, "2 images"},
	} {
		session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Images: c.images})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		h.waitIdle(t, session.ID)
		if session.Title != c.want {
			t.Errorf("title = %q, want %q", session.Title, c.want)
		}
	}
}

func TestImagesAreChecked(t *testing.T) {
	h := newHarness(t, "ok")
	start := func(images ...Image) error {
		_, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Look", Images: images})
		return err
	}
	many := make([]Image, MaxImages+1)
	for i := range many {
		many[i] = Image{Data: testPNG}
	}
	big := append(append([]byte(nil), testPNG...), make([]byte, MaxImageBytes)...)
	half := append(append([]byte(nil), testPNG...), make([]byte, MaxImagesBytes/3)...)
	for _, c := range []struct {
		images []Image
		want   string
	}{
		{many, "at most 10 images"},
		{[]Image{{Name: "huge.png", Data: big}}, "huge.png is 20.1 MB; an image can be at most 20 MB"},
		{[]Image{{Name: "notes.txt", Data: []byte("just some text")}}, "notes.txt isn't a PNG, JPEG, GIF or WebP image"},
		{[]Image{{Data: testPNG}, {Data: []byte("<svg xmlns='http://www.w3.org/2000/svg'/>")}}, "Image 2 isn't a PNG"},
		{[]Image{{Data: nil}}, "Image 1 is empty"},
		{[]Image{{Data: half}, {Data: half}, {Data: half}}, "the images come to 40.1 MB; a message's can come to at most 40 MB"},
	} {
		err := start(c.images...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want an error saying %q, got %v", c.want, err)
		}
	}
	if len(h.sessions(t)) != 0 {
		t.Errorf("a refused message should start no chat")
	}
	if err := start(Image{Data: testPNG}, Image{Data: testJPEG}, Image{Data: testGIF}, Image{Data: testWebP}); err != nil {
		t.Errorf("every kind should be taken: %v", err)
	}
	if _, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "  "}); !errors.Is(err, ErrEmpty) {
		t.Errorf("a message of neither words nor images is empty: %v", err)
	}
}

func TestByteSizeRoundsUpToATenth(t *testing.T) {
	for n, want := range map[int]string{
		800:                "800 bytes",
		340 << 10:          "340 KB",
		340<<10 + 1:        "340.1 KB",
		12 << 20:           "12 MB",
		12<<20 + 3<<19:     "13.5 MB",
		MaxImageBytes:      "20 MB",
		MaxImageBytes + 1:  "20.1 MB",
		MaxImagesBytes - 1: "40 MB",
	} {
		if got := byteSize(n); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestAChatWhoseImagesCantBeStoredIsntKept(t *testing.T) {
	h := newHarness(t, "ok")
	// The chats' directory is a file, so no chat's working directory can be made.
	blocked := filepath.Join(t.TempDir(), "chats")
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.m.Dir = func() (string, error) { return blocked, nil }
	_, err := h.m.Start(context.Background(), StartRequest{
		Owner: "acme", Repo: "widgets", Number: 42, Images: []Image{{Name: "shot.png", Data: testPNG}},
	})
	if err == nil || !strings.Contains(err.Error(), "storing the images") {
		t.Fatalf("Start should fail storing the images, got %v", err)
	}
	if sessions := h.sessions(t); len(sessions) != 0 {
		t.Errorf("the chat that failed to start should be gone, the list holds %+v", sessions)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.changes) != 0 {
		t.Errorf("a chat that never started shouldn't be announced: %q", h.changes)
	}
}

func TestTheSameImageTwiceIsOneFile(t *testing.T) {
	dir := t.TempDir()
	stored, err := saveImages(dir, []Image{{Name: "a.png", Data: testPNG}, {Name: "b.png", Data: testPNG}})
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || stored[0].File != stored[1].File || stored[0].Name != "a.png" || stored[1].Name != "b.png" {
		t.Errorf("stored = %+v", stored)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, ImagesDir))
	if len(entries) != 1 {
		t.Errorf("the images directory should hold one file, holds %d", len(entries))
	}
}

func TestCleanImageName(t *testing.T) {
	for in, want := range map[string]string{
		"shot.png":                 "shot.png",
		"/home/me/Pictures/a.png":  "a.png",
		`C:\Users\me\b.jpg`:        "b.jpg",
		"  two\nlines\t.png ":      "two lines .png",
		"":                         "",
		"/":                        "",
		strings.Repeat("x", 200):   strings.Repeat("x", 120),
		"../../etc/passwd":         "passwd",
		"name with\x00control.gif": "name with control.gif",
	} {
		if got := cleanImageName(in); got != want {
			t.Errorf("cleanImageName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAForkCarriesItsImages(t *testing.T) {
	h := newHarness(t, "ok")
	session, err := h.m.Start(context.Background(), StartRequest{
		Owner: "acme", Repo: "widgets", Number: 42, Message: "What's wrong here?", Images: []Image{{Data: testPNG}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, session.ID)
	file := MessageImages(h.view(t, session.ID).Messages[0].Meta)[0].File

	fork, err := h.m.Fork(session.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, fork.ID)
	if data, err := os.ReadFile(filepath.Join(h.dir, fork.ID, file)); err != nil || !bytes.Equal(data, testPNG) {
		t.Fatalf("the fork should have a copy of the image: %v", err)
	}
	if path, mime, err := h.m.ImagePath(fork.ID, file); err != nil || mime != "image/png" || path != filepath.Join(h.dir, fork.ID, file) {
		t.Errorf("ImagePath on the fork = %q %q %v", path, mime, err)
	}
	// The original going doesn't take the fork's with it.
	if err := h.m.Delete(session.ID); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, session.ID)

	if err := h.m.Send(context.Background(), fork.ID, "And now?"); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, fork.ID)
	runs := h.runs()
	opening := runs[len(runs)-1]
	if opening.flag("--input-format") != "" {
		t.Errorf("the fork's message attaches no images itself: %q", opening.Args)
	}
	if want := "**Reviewer:** What's wrong here? (attached " + file + ", in your working directory)"; !strings.Contains(opening.Stdin, want) {
		t.Errorf("the history should say where the earlier image is, %q:\n%s", want, opening.Stdin)
	}
}

func TestImagePathOnlyServesAChatsImages(t *testing.T) {
	h := newHarness(t, "ok")
	session, err := h.m.Start(context.Background(), StartRequest{Owner: "acme", Repo: "widgets", Number: 42, Message: "Hm", Images: []Image{{Data: testWebP}}})
	if err != nil {
		t.Fatal(err)
	}
	h.waitIdle(t, session.ID)
	file := MessageImages(h.view(t, session.ID).Messages[0].Meta)[0].File
	if path, mime, err := h.m.ImagePath(session.ID, file); err != nil || mime != "image/webp" || !strings.HasSuffix(path, file) {
		t.Errorf("ImagePath = %q %q %v", path, mime, err)
	}
	if path, err := h.m.ImageFile(session.ID, file); err != nil || path != filepath.Join(h.dir, session.ID, file) {
		t.Errorf("ImageFile = %q %v, want it in the manager's directory", path, err)
	}
	for _, bad := range []string{"pr.diff", "images/../pr.diff", "../other/images/0123456789abcdef.png", "images/0123456789abcdef.svg", "/etc/passwd"} {
		if _, _, err := h.m.ImagePath(session.ID, bad); !errors.Is(err, ErrBadImageFile) {
			t.Errorf("ImagePath(%q) = %v, want ErrBadImageFile", bad, err)
		}
	}
	if _, _, err := h.m.ImagePath("no-such-chat", file); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown chat: %v", err)
	}
	if _, _, err := h.m.ImagePath(session.ID, "images/0123456789abcdef0123456789abcdef.png"); err == nil {
		t.Errorf("an image the chat doesn't have should be refused")
	}
}

func TestACPSendsImagesAsTheAgentTakesThem(t *testing.T) {
	dir := t.TempDir()
	stored, err := saveImages(dir, []Image{{Name: "shot.png", Data: testPNG}})
	if err != nil {
		t.Fatal(err)
	}
	images := turnImages(dir, stored)
	for _, c := range []struct {
		flags  string
		inline bool
	}{{"images", true}, {"", false}} {
		b, logs, _ := newACPTestBackend(t, c.flags, config.ChatBackendSettings{})
		_, _, err := runTurn(t, b, Turn{WorkDir: dir, Prompt: "@plain look", Images: images})
		if err != nil {
			t.Fatalf("%q: Turn: %v", c.flags, err)
		}
		var prompt sentPrompt
		for _, e := range logs() {
			if e.method() == "session/prompt" {
				e.params(&prompt)
			}
		}
		if len(prompt.Prompt) != 2 || prompt.Prompt[0].Text != "@plain look" {
			t.Fatalf("%q: the prompt should be its text, then the image: %+v", c.flags, prompt.Prompt)
		}
		block := prompt.Prompt[1]
		uri := "file://" + filepath.ToSlash(images[0].Path)
		if c.inline {
			if block.Type != "image" || block.MIMEType != "image/png" || block.Data != base64.StdEncoding.EncodeToString(testPNG) || block.URI != uri {
				t.Errorf("an agent that takes images gets the image: %+v", block)
			}
		} else if block.Type != "resource_link" || block.URI != uri || block.Name != "shot.png" ||
			block.MIMEType != "image/png" || block.Size != int64(len(testPNG)) || block.Data != "" {
			t.Errorf("an agent that doesn't gets a link to the file: %+v", block)
		}
	}
}
