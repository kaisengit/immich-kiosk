package routes

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/damongolding/immich-kiosk/internal/imagestore"
	"github.com/damongolding/immich-kiosk/internal/kiosk"
	"github.com/labstack/echo/v5"
)

var frameImageURL = regexp.MustCompile(regexp.QuoteMeta(imagestore.RoutePrefix) + `[0-9a-f]+`)

// serveFrameImage requests a published frame image by token.
func serveFrameImage(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, imagestore.RoutePrefix+token, nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.SetPathValues(echo.PathValues{{Name: "token", Value: token}})

	if err := FrameImage(c); err != nil {
		e.HTTPErrorHandler(c, err)
	}
	return rec
}

func TestFrameImage_UnknownToken(t *testing.T) {
	if rec := serveFrameImage(t, "0123456789abcdef"); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestImage_ServesRandomAssetAsJPEG(t *testing.T) {
	rt := newRouteTest(t)
	rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("img-1", 4, 3)+"]"))
	rt.immich.Handle("GET /api/assets/img-1/thumbnail", respondPNG(t, 4, 3))

	rec, err := rt.serve(Image(rt.cfg, rt.com), http.MethodGet, "/image")
	if err != nil {
		t.Fatalf("Image() error = %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("X-Immich-Asset-ID"); got != "img-1" {
		t.Errorf("X-Immich-Asset-ID = %q, want %q", got, "img-1")
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", got)
	}
	if _, decodeErr := jpeg.Decode(bytes.NewReader(rec.Body.Bytes())); decodeErr != nil {
		t.Errorf("body is not a valid JPEG: %v", decodeErr)
	}

	if n := len(rt.immich.RequestsTo(http.MethodPost, "/api/search/random")); n != 1 {
		t.Errorf("random search requests = %d, want 1", n)
	}
	thumbs := rt.immich.RequestsTo(http.MethodGet, "/api/assets/img-1/thumbnail")
	if len(thumbs) != 1 {
		t.Fatalf("thumbnail requests = %d, want 1", len(thumbs))
	}
	if got := thumbs[0].Header.Get("x-api-key"); got != "test-api-key" {
		t.Errorf("x-api-key = %q, want %q", got, "test-api-key")
	}
}

func TestNewAsset_RendersRandomImage(t *testing.T) {
	rt := newRouteTest(t)

	if rt.cfg.ImageDelivery != kiosk.ImageDeliveryURL {
		t.Fatalf("default image_delivery = %q, want %q", rt.cfg.ImageDelivery, kiosk.ImageDeliveryURL)
	}
	rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("img-1", 4, 3)+"]"))
	rt.immich.Handle("GET /api/assets/img-1/thumbnail", respondPNG(t, 4, 3))

	rec, err := rt.serve(NewAsset(rt.cfg, rt.com), http.MethodPost, "/asset/new")
	if err != nil {
		t.Fatalf("NewAsset() error = %v", err)
	}

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", got)
	}
	body := rec.Body.String()
	if strings.Contains(body, "data:image/jpeg;base64,") {
		t.Errorf("rendered page inlines the image as base64; want a %s URL", imagestore.RoutePrefix)
	}

	src := frameImageURL.FindString(body)
	if src == "" {
		t.Fatalf("rendered page has no frame image URL; body starts: %.200s", body)
	}
	img := serveFrameImage(t, strings.TrimPrefix(src, imagestore.RoutePrefix))
	if img.Code != http.StatusOK {
		t.Fatalf("frame image status = %d, want %d", img.Code, http.StatusOK)
	}
	if got := img.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Errorf("frame image Content-Type = %q, want image/jpeg", got)
	}
	if got := img.Header().Get("Cache-Control"); got != imagestore.CacheControl {
		t.Errorf("frame image Cache-Control = %q, want %q", got, imagestore.CacheControl)
	}
	if _, decodeErr := jpeg.Decode(bytes.NewReader(img.Body.Bytes())); decodeErr != nil {
		t.Errorf("frame image is not a valid JPEG: %v", decodeErr)
	}
	if n := len(rt.immich.RequestsTo(http.MethodGet, "/api/assets/img-1/thumbnail")); n != 1 {
		t.Errorf("thumbnail requests = %d, want 1", n)
	}
}

// TestNewAsset_InlineDelivery checks that inline delivery embeds the image in
// the page and does not hand out frame image URLs.
func TestNewAsset_InlineDelivery(t *testing.T) {
	rt := newRouteTest(t)
	rt.cfg.ImageDelivery = kiosk.ImageDeliveryInline
	rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("img-1", 4, 3)+"]"))
	rt.immich.Handle("GET /api/assets/img-1/thumbnail", respondPNG(t, 4, 3))

	rec, err := rt.servePost(NewAsset(rt.cfg, rt.com), "/asset/new", url.Values{})
	if err != nil {
		t.Fatalf("NewAsset() error = %v", err)
	}

	body := rec.Body.String()
	if src := mainImageSrc(t, body); !strings.HasPrefix(src, "data:image/jpeg;base64,") {
		t.Errorf("main image src = %.40s…, want a base64 data URI", src)
	}
	if strings.Contains(body, imagestore.RoutePrefix) {
		t.Errorf("inline delivery rendered a %s URL", imagestore.RoutePrefix)
	}
}

// TestNewAsset_ImageDeliveryParam checks that image_delivery can be chosen
// per device. The page's URL queries reach asset requests as form fields.
func TestNewAsset_ImageDeliveryParam(t *testing.T) {
	rt := newRouteTest(t)
	rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("img-1", 4, 3)+"]"))
	rt.immich.Handle("GET /api/assets/img-1/thumbnail", respondPNG(t, 4, 3))

	form := url.Values{"image_delivery": {"inline"}}
	rec, err := rt.servePost(NewAsset(rt.cfg, rt.com), "/asset/new", form)
	if err != nil {
		t.Fatalf("NewAsset() error = %v", err)
	}

	if src := mainImageSrc(t, rec.Body.String()); !strings.HasPrefix(src, "data:image/jpeg;base64,") {
		t.Errorf("main image src = %.40s…, want a base64 data URI", src)
	}
}

func TestNewAsset_RendersErrorWhenImmichFails(t *testing.T) {
	rt := newRouteTest(t)
	rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusInternalServerError, `{"message":"immich is down"}`))

	rec, err := rt.serve(NewAsset(rt.cfg, rt.com), http.MethodPost, "/asset/new")
	if err != nil {
		t.Fatalf("NewAsset() error = %v, want the error rendered as a page", err)
	}

	// Errors are rendered as an HTML partial (status 200) so htmx swaps it in.
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if body := rec.Body.String(); !strings.Contains(body, "immich is down") {
		t.Errorf("error page does not include Immich's message; body starts: %.300s", body)
	}
	if n := len(rt.immich.RequestsTo(http.MethodGet, "/api/assets/img-1/thumbnail")); n != 0 {
		t.Errorf("thumbnail requests = %d, want 0", n)
	}
}

// TestPreviousAsset_MatchesNewAssetImage checks that going back to an asset
// shows it exactly as it was first displayed: same resizing (optimize_images)
// and same output format.
func TestPreviousAsset_MatchesNewAssetImage(t *testing.T) {
	rt := newRouteTest(t)
	rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("img-2", 400, 300)+"]"))
	rt.immich.Handle("GET /api/assets/img-2", respondJSON(http.StatusOK, imageAssetJSON("img-2", 400, 300)))
	rt.immich.Handle("GET /api/assets/img-2/thumbnail", respondPNG(t, 400, 300))

	form := url.Values{
		"client_width":    {"200"},
		"client_height":   {"100"},
		"image_fit":       {"cover"},
		"optimize_images": {"true"},
	}

	newRec, err := rt.servePost(NewAsset(rt.cfg, rt.com), "/asset/new", form)
	if err != nil {
		t.Fatalf("NewAsset() error = %v", err)
	}

	form["history"] = []string{"img-2:", "img-3:"}
	prevRec, err := rt.servePost(PreviousHistoryAsset(rt.cfg, rt.com), "/asset/previous", form)
	if err != nil {
		t.Fatalf("PreviousHistoryAsset() error = %v", err)
	}

	// Identical images get identical URLs.
	if newSrc, prevSrc := mainImageSrc(t, newRec.Body.String()), mainImageSrc(t, prevRec.Body.String()); newSrc != prevSrc {
		t.Errorf("previous image URL %q differs from new-asset URL %q", prevSrc, newSrc)
	}

	newImg := fetchMainImage(t, newRec.Body.String())
	prevImg := fetchMainImage(t, prevRec.Body.String())

	info, err := jpeg.DecodeConfig(bytes.NewReader(prevImg.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 200 || info.Height != 150 {
		t.Errorf("history image = %dx%d, want 200x150 for cover", info.Width, info.Height)
	}
	if got := prevImg.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Errorf("previous image Content-Type = %q, want image/jpeg", got)
	}
	if !bytes.Equal(newImg.Body.Bytes(), prevImg.Body.Bytes()) {
		t.Errorf("previous image differs from the new-asset image (%d vs %d bytes)", prevImg.Body.Len(), newImg.Body.Len())
	}
}

// fetchMainImage serves the frame image behind the "Main image" src.
func fetchMainImage(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()

	src := mainImageSrc(t, body)
	token, ok := strings.CutPrefix(src, imagestore.RoutePrefix)
	if !ok {
		t.Fatalf("main image src = %.40s…, want a %s URL", src, imagestore.RoutePrefix)
	}

	rec := serveFrameImage(t, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("frame image status = %d, want %d", rec.Code, http.StatusOK)
	}
	return rec
}

var (
	mainImageSrcPattern = regexp.MustCompile(`<img[^>]*alt="Main image"[^>]*>`)
	srcAttrPattern      = regexp.MustCompile(`src="([^"]+)"`)
)

// mainImageSrc returns the src of the "Main image" <img> in a rendered frame.
func mainImageSrc(t *testing.T, body string) string {
	t.Helper()

	tag := mainImageSrcPattern.FindString(body)
	if tag == "" {
		t.Fatalf("no main image in body; starts: %.200s", body)
	}
	m := srcAttrPattern.FindStringSubmatch(tag)
	if m == nil {
		t.Fatalf("main image has no src: %s", tag)
	}
	return m[1]
}

func TestImage_OptimizedDimensions(t *testing.T) {
	for _, tc := range []struct {
		name, options string
		width, height int
	}{
		{"contain", "", 80, 60},
		{"cover", "image_fit=cover", 100, 75},
		{"zoom contain", "image_effect=zoom", 96, 72},
		{"zoom cover", "image_effect=zoom&image_fit=cover", 120, 90},
		{"smart zoom forces cover", "image_effect=smart-zoom", 120, 90},
		{"custom smart zoom at 2x density", "image_effect=smart-zoom&image_effect_amount=130&client_pixel_ratio=2", 260, 195},
		{"fractional pixel ratio", "client_pixel_ratio=1.5", 120, 90},
		{"no enlargement", "image_effect=smart-zoom&client_pixel_ratio=4", 400, 300},
		{"invalid pixel ratio", "client_pixel_ratio=-1", 80, 60},
		{"height constrains cover", "image_fit=cover&client_width=48", 80, 60},
		{"height constrains smart zoom", "image_effect=smart-zoom&client_width=48&image_effect_amount=130", 104, 78},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newRouteTest(t)
			rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("sample", 400, 300)+"]"))
			rt.immich.Handle("GET /api/assets/sample/thumbnail", respondPNG(t, 400, 300))

			rt.cfg.OptimizeImages = true
			rt.cfg.ClientData.Width = 100
			rt.cfg.ClientData.Height = 60
			rt.cfg.ImageEffectAmount = 120
			rec, err := rt.serve(Image(rt.cfg, rt.com), http.MethodGet, "/image?"+tc.options)
			if err != nil {
				t.Fatal(err)
			}
			info, err := jpeg.DecodeConfig(rec.Body)
			if err != nil {
				t.Fatal(err)
			}
			if info.Width != tc.width || info.Height != tc.height {
				t.Errorf("got %dx%d, want %dx%d", info.Width, info.Height, tc.width, tc.height)
			}
		})
	}
}

func TestNewAsset_OptimizedOriginal(t *testing.T) {
	for _, delivery := range []string{kiosk.ImageDeliveryURL, kiosk.ImageDeliveryInline} {
		t.Run(delivery, func(t *testing.T) {
			rt := newRouteTest(t)
			rt.cfg.ImageDelivery = delivery
			rt.cfg.UseOriginalImage = true
			rt.cfg.OptimizeImages = true
			rt.cfg.ImageEffect = "smart-zoom"
			rt.immich.Handle("POST /api/search/random", respondJSON(http.StatusOK, "["+imageAssetJSON("sample", 400, 300)+"]"))
			rt.immich.Handle("GET /api/assets/sample/original", respondPNG(t, 400, 300))
			rt.immich.Handle("GET /api/faces", respondJSON(http.StatusOK, "[]"))

			form := url.Values{"client_width": {"100"}, "client_height": {"60"}, "client_pixel_ratio": {"2"}}
			rec, err := rt.servePost(NewAsset(rt.cfg, rt.com), "/asset/new", form)
			if err != nil {
				t.Fatal(err)
			}
			body := rec.Body.String()
			var data []byte
			if delivery == kiosk.ImageDeliveryURL {
				data = fetchMainImage(t, body).Body.Bytes()
			} else {
				checkBackgroundSize(t, body, 100, 60)
				src := strings.TrimPrefix(mainImageSrc(t, body), "data:image/jpeg;base64,")
				data, err = base64.StdEncoding.DecodeString(src)
				if err != nil {
					t.Fatal(err)
				}
			}
			info, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if info.Width != 240 || info.Height != 180 {
				t.Errorf("got %dx%d, want 240x180", info.Width, info.Height)
			}
		})
	}
}

func checkBackgroundSize(t *testing.T, body string, width, height int) {
	t.Helper()
	background := regexp.MustCompile(`<img[^>]*src="data:image/jpeg;base64,([^"]+)"[^>]*alt="Blurred image background"`).FindStringSubmatch(body)
	if background == nil {
		t.Fatal("missing inline background")
	}
	blur, err := jpeg.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(background[1])))
	if err != nil {
		t.Fatal(err)
	}
	if blur.Width > width || blur.Height > height {
		t.Errorf("background exceeds viewport: %dx%d", blur.Width, blur.Height)
	}
}
