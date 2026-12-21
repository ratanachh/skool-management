package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/storage"
	"go.uber.org/zap"
)

// AssetHandler handles asset uploads, downloads, and presigned ticket requests.
type AssetHandler struct {
	svc             *service.AssetService
	enablePresigned bool
	// Files being sent at once: public by client address, private by user.
	public  *slotPool
	private *slotPool
	// tooLarge keeps logged too-large public keys, so each is logged once an hour at most.
	tooLarge tooLargeLog
}

// Option configures optional AssetHandler behaviour.
type Option func(*AssetHandler)

// WithPresignedRoutes enables or disables the presign and chunked-multipart routes.
// They are off by default until large-document quotas are in place.
func WithPresignedRoutes(enabled bool) Option {
	return func(h *AssetHandler) {
		h.enablePresigned = enabled
	}
}

func NewAssetHandler(svc *service.AssetService, opts ...Option) *AssetHandler {
	h := &AssetHandler{
		svc:     svc,
		public:  newSlotPool(publicSlots, publicSlotsPerAddr),
		private: newSlotPool(privateSlots, privateSlotsPerUser),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

// RegisterRoutes mounts asset endpoints on the fiber router.
func (h *AssetHandler) RegisterRoutes(router fiber.Router) {
	assets := router.Group("/assets")

	// Public asset delivery (bypasses JWT): /public/<tenantId>/<path> is tenant-scoped, while
	// /public/<file> reads a shared object at the public bucket root.
	assets.Get("/public/*", h.GetPublicAsset)

	// Protected asset endpoints: staff only. No portal feature uses files in increment 1,
	// so PARENT and STUDENT are refused before any key, body or object is looked at.
	assets.Get("/private/*", requireStaffRole, h.GetPrivateAsset)
	assets.Post("/upload", requireStaffRole, h.UploadSmallAsset)
	if h.enablePresigned {
		assets.Post("/private/presign-download", requireStaffRole, h.PresignDownload)
		assets.Post("/upload/presign", requireStaffRole, h.PresignUpload)
		assets.Post("/upload/multipart/initiate", requireStaffRole, h.InitiateMultipart)
		assets.Post("/upload/multipart/presign-parts", requireStaffRole, h.PresignMultipartParts)
		assets.Post("/upload/multipart/complete", requireStaffRole, h.CompleteMultipart)
		assets.Post("/upload/multipart/abort", requireStaffRole, h.AbortMultipart)
	}
	assets.Delete("/*", requireStaffRole, h.DeleteAsset)
}

// errAssetForbidden is the one generic answer every refused role gets: it names no key,
// tenant or file.
var errAssetForbidden = apperr.New("Forbidden")

// errAuthenticationRequired answers a protected route reached with no verified identity at all,
// which only a caller going around the API gateway can do: the gateway refuses those first.
var errAuthenticationRequired = apperr.New("Authentication required")

// requireStaffRole refuses a caller with no verified identity (401) and every caller whose verified
// role is not a staff role (403).
func requireStaffRole(c *fiber.Ctx) error {
	if middleware.UserID(c) == "" && middleware.UserRole(c) == "" {
		setFailureHeaders(c)
		return response.FromError(c, fiber.StatusUnauthorized, errAuthenticationRequired)
	}
	if !rbac.IsStaffRole(middleware.UserRole(c)) {
		setFailureHeaders(c)
		return response.FromError(c, fiber.StatusForbidden, errAssetForbidden)
	}
	return c.Next()
}

// Client-safe answers of the delivery routes.
var (
	errAssetPathRequired   = apperr.New("asset path is required")
	errAssetPathInvalid    = apperr.New("invalid asset path")
	errAssetNotFound       = apperr.New("Asset not found")
	errPrivateNotFound     = apperr.New("Private asset not found")
	errMissingTenant       = apperr.New("Missing tenant identification")
	errOtherTenantsAsset   = apperr.New("Forbidden: asset belongs to another tenant")
	errPublicStreamFailed  = apperr.New("Failed to stream public asset")
	errPrivateStreamFailed = apperr.New("Failed to stream private asset")
	errAssetBusy           = apperr.New("Too many files are being sent; try again shortly")
	errAssetTooLarge       = apperr.New("This file is too large to open here.")
	errRangeNotSatisfiable = apperr.New("Requested range not satisfiable")
)

// deliveryCSP is sent with every file and every 304: nothing in a delivered file may run, load or
// be shown as part of the site, also when it is opened directly or framed.
const deliveryCSP = "default-src 'none'; sandbox"

// shownInline lists the only stored types a browser may show in place, with the type sent for each.
// Every other stored type, SVG included, is a download.
var shownInline = map[string]string{
	"image/png":   "image/png",
	"image/x-png": "image/png",
	"image/jpeg":  "image/jpeg",
	"image/jpg":   "image/jpeg",
	"image/pjpeg": "image/jpeg",
	"image/webp":  "image/webp",
	"image/gif":   "image/gif",
}

// deliveredType decides from a stored type what a browser is sent: the type and whether the file
// is shown in place. Only a stored value that is exactly one known media type, with or without
// parameters, keeps a type; anything else, including two values or control and non-ASCII bytes,
// is sent as a download of unknown type. The file's bytes and name are never consulted.
func deliveredType(stored string) (contentType string, inline bool) {
	for i := 0; i < len(stored); i++ {
		if b := stored[i]; b < 0x20 || b >= 0x7f || b == ',' {
			return "application/octet-stream", false
		}
	}
	mediaType, _, _ := strings.Cut(stored, ";")
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if sent, ok := shownInline[mediaType]; ok {
		return sent, true
	}
	if mediaType == "image/svg+xml" {
		// An <img> needs the type to draw it; opened directly it is a download.
		return mediaType, false
	}
	return "application/octet-stream", false
}

// setDeliveryHeaders sets the four headers that decide how a browser treats a delivered file. It
// is called last on every file answer and every 304, so nothing set earlier can override it.
func setDeliveryHeaders(c *fiber.Ctx, storedType string) {
	contentType, inline := deliveredType(storedType)
	c.Set(fiber.HeaderContentType, contentType)
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
	c.Set(fiber.HeaderContentSecurityPolicy, deliveryCSP)
	if inline {
		c.Response().Header.Del(fiber.HeaderContentDisposition)
	} else {
		// No file name: the browser takes the last part of the URL, and a key never enters a header.
		c.Set(fiber.HeaderContentDisposition, "attachment")
	}
}

// deliveryETag is the validator of a stored object. Its prefix makes every validator issued before
// the delivery rules invalid, so a cached answer with old headers is fetched again in full.
func deliveryETag(storageETag string) string {
	return `"v2-` + strings.Trim(storageETag, `"`) + `"`
}

// etagMatches compares an If-None-Match value weakly against etag: it accepts a list, W/ and *.
func etagMatches(ifNoneMatch string, etag string) bool {
	for candidate := range strings.SplitSeq(ifNoneMatch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

// setFailureHeaders makes a failure of an asset route carry nothing of a file: no validator,
// disposition or shared caching, so one refusal is never kept in place of the file.
func setFailureHeaders(c *fiber.Ctx) {
	header := &c.Response().Header
	for _, name := range []string{fiber.HeaderETag, fiber.HeaderContentDisposition, fiber.HeaderContentSecurityPolicy,
		fiber.HeaderAcceptRanges, fiber.HeaderContentRange, fiber.HeaderCrossOriginResourcePolicy} {
		header.Del(name)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
}

// deliveryFailure answers a failed delivery with err and the failure headers.
func deliveryFailure(c *fiber.Ctx, status int, err error) error {
	c.Response().ResetBody()
	setFailureHeaders(c)
	return response.FromError(c, status, err)
}

// deliveryBusy answers a request that found no free slot.
func deliveryBusy(c *fiber.Ctx) error {
	c.Set(fiber.HeaderRetryAfter, "5")
	return deliveryFailure(c, fiber.StatusServiceUnavailable, errAssetBusy)
}

// delivery is one file answer in progress. Until its body is handed to the server, done gives back
// its slot and ends its body's context; it runs deferred, so a panic gives them back too.
type delivery struct {
	release  func()
	cancel   context.CancelFunc
	handedOn bool
}

func (d *delivery) done() {
	if d.handedOn {
		return
	}
	d.release()
	if d.cancel != nil {
		d.cancel()
	}
}

// send opens bytes start to end (0,0: all) of a located file and hands them to the server, which
// writes them after the handler has returned and then closes the body. The body has its own
// context: the request's ends when the handler returns. A failed or short read cuts the connection,
// never padding a short file.
func (h *AssetHandler) send(c *fiber.Ctx, d *delivery, asset service.StoredAsset, start int64, end int64, length int64, failed error) error {
	// The one allowed exception to "defer cancel()": the body's Close cancels it, after the last byte.
	ctx, cancel := context.WithTimeout(context.Background(), bodyTimeout)
	d.cancel = cancel
	object, err := h.svc.OpenAsset(ctx, asset, start, end)
	if err != nil {
		logger.Error("Failed to open asset", zap.String("key", asset.Key()), zap.Error(err))
		return deliveryFailure(c, fiber.StatusInternalServerError, failed)
	}
	c.Response().SetBodyStream(newAssetBody(object, length, cancel, d.release), int(length))
	d.handedOn = true
	return nil
}

// tooLargeLog logs a too-large public key once an hour at most, so a burst of requests for one file
// does not become a burst of log lines.
type tooLargeLog struct {
	mu     sync.Mutex
	logged map[string]time.Time
}

func (l *tooLargeLog) log(key string, size int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if last, ok := l.logged[key]; ok && now.Sub(last) < time.Hour {
		return
	}
	if l.logged == nil || len(l.logged) >= 1024 {
		l.logged = make(map[string]time.Time)
	}
	l.logged[key] = now
	logger.Warn("Public asset is above the delivery limit", zap.String("key", key), zap.Int64("size", size))
}

// GetPublicAsset godoc
// @Summary      Stream public asset
// @Description  Retrieves public school branding, logos, and avatars with caching headers. Only png, jpeg, webp and gif are shown in place; every other stored type is sent as an attachment, as application/octet-stream except SVG, which keeps image/svg+xml. Every file and 304 answer carries nosniff and a sandboxing Content-Security-Policy. The ETag is quoted; If-None-Match is compared weakly. A file above 10 MB is answered 404. HEAD answers the headers only. When too many files are being sent at once the answer is 503 with Retry-After
// @Tags         Assets (Public)
// @Produce      octet-stream
// @Param        filepath path string true "Tenant ID and file path (e.g. tenant-x/branding/logo.png), or a single shared root file name (e.g. school-logo.png)"
// @Success      200 {file} binary
// @Success      304 "Not modified: the If-None-Match validator is current"
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assets/public/{filepath} [get]
// @Router       /assets/public/{filepath} [head]
func (h *AssetHandler) GetPublicAsset(c *fiber.Ctx) error {
	relativePath := strings.TrimPrefix(c.Params("*"), "/")
	if relativePath == "" {
		return deliveryFailure(c, fiber.StatusBadRequest, errAssetPathRequired)
	}

	release, ok := h.public.acquire(addressKey(middleware.ClientIP(c)))
	if !ok {
		return deliveryBusy(c)
	}
	d := &delivery{release: release}
	defer d.done()

	ctx, cancel := context.WithTimeout(c.UserContext(), statTimeout)
	defer cancel()

	var asset service.StoredAsset
	var err error
	tenantID, tenantPath, scoped := strings.Cut(relativePath, "/")
	if scoped {
		asset, err = h.svc.StatPublicAsset(ctx, tenantID, tenantPath)
	} else {
		asset, err = h.svc.StatSharedPublicAsset(ctx, relativePath)
	}
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return deliveryFailure(c, fiber.StatusNotFound, errAssetNotFound)
		}
		if errors.Is(err, storage.ErrInvalidObjectKey) {
			return deliveryFailure(c, fiber.StatusBadRequest, errAssetPathInvalid)
		}
		logger.Error("Failed to fetch public asset", zap.String("path", relativePath), zap.Error(err))
		return deliveryFailure(c, fiber.StatusInternalServerError, errPublicStreamFailed)
	}
	info := asset.Info
	// The constant, not the configured upload limit: lowering uploads must not hide existing files.
	if info.Size > config.MaxDirectUploadSize {
		h.tooLarge.log(asset.Key(), info.Size)
		return deliveryFailure(c, fiber.StatusNotFound, errAssetNotFound)
	}

	etag := deliveryETag(info.ETag)
	c.Set(fiber.HeaderContentLength, strconv.FormatInt(info.Size, 10))
	c.Set(fiber.HeaderETag, etag)
	c.Set(fiber.HeaderCacheControl, "public, max-age=86400, stale-while-revalidate=3600")
	setDeliveryHeaders(c, info.ContentType)

	if etagMatches(c.Get(fiber.HeaderIfNoneMatch), etag) {
		return c.SendStatus(fiber.StatusNotModified)
	}
	if c.Method() == fiber.MethodHead {
		return nil
	}
	return h.send(c, d, asset, 0, 0, info.Size, errPublicStreamFailed)
}

// GetPrivateAsset godoc
// @Summary      Stream private asset
// @Description  Streams a tenant-isolated private asset. One byte range is supported (a-b, a- or -n); several ranges, other units and bad syntax are ignored, and If-Range other than the current ETag ignores Range. Only png, jpeg, webp and gif are shown in place; every other stored type is sent as an attachment, as application/octet-stream except SVG, which keeps image/svg+xml. Answers carry nosniff, a sandboxing Content-Security-Policy and Cache-Control private, no-store. More than 10 MB to send is answered 422. HEAD answers the headers only. When too many files are being sent at once the answer is 503 with Retry-After
// @Tags         Assets (Private)
// @Produce      octet-stream
// @Security     BearerAuth
// @Param        filepath path string true "Object key: tenant ID, category, entity and file"
// @Param        Range header string false "One byte range, e.g. bytes=0-1023"
// @Success      200 {file} binary
// @Success      206 {file} binary
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      416 {object} response.APIResponse
// @Failure      422 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assets/private/{filepath} [get]
// @Router       /assets/private/{filepath} [head]
func (h *AssetHandler) GetPrivateAsset(c *fiber.Ctx) error {
	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return deliveryFailure(c, fiber.StatusUnauthorized, errMissingTenant)
	}

	release, ok := h.private.acquire(middleware.UserID(c))
	if !ok {
		return deliveryBusy(c)
	}
	d := &delivery{release: release}
	defer d.done()

	ctx, cancel := context.WithTimeout(c.UserContext(), statTimeout)
	defer cancel()

	objectKey := strings.TrimPrefix(strings.TrimPrefix(c.Params("*"), "/"), "private/")
	asset, err := h.svc.StatPrivateAsset(ctx, tenantID, objectKey)
	if err != nil {
		if errors.Is(err, storage.ErrTenantMismatch) {
			return deliveryFailure(c, fiber.StatusForbidden, errOtherTenantsAsset)
		}
		if errors.Is(err, storage.ErrObjectNotFound) {
			return deliveryFailure(c, fiber.StatusNotFound, errPrivateNotFound)
		}
		logger.Error("Failed to fetch private asset", zap.String("tenant_id", tenantID), zap.String("key", objectKey), zap.Error(err))
		return deliveryFailure(c, fiber.StatusInternalServerError, errPrivateStreamFailed)
	}
	info := asset.Info
	etag := deliveryETag(info.ETag)

	var first, end int64
	outcome := rangeIgnored
	if c.Method() != fiber.MethodHead {
		if ifRange := c.Get(fiber.HeaderIfRange); ifRange == "" || ifRange == etag {
			first, end, outcome = byteRange(c.Get(fiber.HeaderRange), info.Size)
		}
	}
	if outcome == rangeUnsatisfiable {
		setFailureHeaders(c)
		c.Set(fiber.HeaderContentRange, "bytes */"+strconv.FormatInt(info.Size, 10))
		c.Response().ResetBody()
		return response.FromError(c, fiber.StatusRequestedRangeNotSatisfiable, errRangeNotSatisfiable)
	}
	length := info.Size
	if outcome == rangePartial {
		length = end - first + 1
	}
	if length > config.MaxDirectUploadSize {
		return deliveryFailure(c, fiber.StatusUnprocessableEntity, errAssetTooLarge)
	}

	c.Set(fiber.HeaderETag, etag)
	c.Set(fiber.HeaderAcceptRanges, "bytes")
	// The web proxy turns the session cookie into a token, so a cache in front never sees who asked.
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	c.Set(fiber.HeaderCrossOriginResourcePolicy, "same-origin")
	if outcome == rangePartial {
		c.Status(fiber.StatusPartialContent)
		c.Set(fiber.HeaderContentRange, fmt.Sprintf("bytes %d-%d/%d", first, end, info.Size))
	}
	c.Set(fiber.HeaderContentLength, strconv.FormatInt(length, 10))
	setDeliveryHeaders(c, info.ContentType)

	if c.Method() == fiber.MethodHead {
		return nil
	}
	return h.send(c, d, asset, first, end, length, errPrivateStreamFailed)
}

type presignDownloadRequest struct {
	ObjectKey string `json:"object_key"`
}

// PresignDownload godoc
// @Summary      Generate pre-signed download URL
// @Description  Generates a time-limited pre-signed GET URL for direct browser download. The URL carries signed response-content-disposition=attachment and response-content-type=application/octet-stream, so storage answers it as a download
// @Tags         Assets (Private)
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body body presignDownloadRequest true "Download Request"
// @Success      200 {object} response.APIResponse{data=service.PresignDownloadResult}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/private/presign-download [post]
func (h *AssetHandler) PresignDownload(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	var req presignDownloadRequest
	if err := c.BodyParser(&req); err != nil || req.ObjectKey == "" {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request: object_key is required")
	}

	res, err := h.svc.GeneratePresignedDownloadURL(ctx, tenantID, req.ObjectKey)
	if err != nil {
		if errors.Is(err, storage.ErrTenantMismatch) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: asset belongs to another tenant")
		}
		logger.Error("Failed to presign download URL", zap.String("tenant_id", tenantID), zap.String("key", req.ObjectKey), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to generate presigned download URL")
	}

	return response.Success(c, res)
}

// UploadSmallAsset godoc
// @Summary      Upload small asset (request body up to 10 MB)
// @Description  Uploads an asset directly via multipart/form-data through the API Gateway. The limit is for the whole request body, so the file itself must be slightly smaller; larger files use a pre-signed URL. Files a browser could run (HTML, XML, JavaScript, CSS and similar, by sniffed type or name) are refused with 400 "this file type is not allowed"
// @Tags         Assets (Upload)
// @Accept       multipart/form-data
// @Produce      json
// @Security     BearerAuth
// @Param        file formData file true "Binary asset payload"
// @Param        visibility formData string false "Visibility: public or private (default: private)"
// @Param        category formData string false "Category folder (e.g. avatars, assignments)"
// @Param        entity_id formData string false "Associated entity ID"
// @Success      201 {object} response.APIResponse{data=service.AssetMetadataDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      413 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/upload [post]
func (h *AssetHandler) UploadSmallAsset(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	fileHeader, err := c.FormFile("file")
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Missing file in multipart form")
	}

	// Dynamic limit from config/env (default and ceiling 10 MB)
	limit := h.svc.MaxSmallUploadSize()
	if fileHeader.Size > limit {
		return response.Error(c, fiber.StatusBadRequest, fmt.Sprintf("File size (%d bytes) exceeds maximum small upload limit (%d bytes); use presigned upload", fileHeader.Size, limit))
	}

	fileReader, err := fileHeader.Open()
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, "Failed to read uploaded file")
	}
	defer fileReader.Close()

	// Sniff MIME type from the first 512 bytes
	buf := make([]byte, 512)
	n, _ := fileReader.Read(buf)
	contentType := uploadContentType(http.DetectContentType(buf[:n]), fileHeader.Filename)
	// Rewind reader with combined buffer
	combinedReader := io.MultiReader(strings.NewReader(string(buf[:n])), fileReader)

	visibility := c.FormValue("visibility", "private")
	category := c.FormValue("category", "general")
	entityID := c.FormValue("entity_id", "")

	dto := service.UploadSmallAssetDTO{
		TenantID:    tenantID,
		Visibility:  visibility,
		Category:    category,
		EntityID:    entityID,
		Filename:    fileHeader.Filename,
		ContentType: contentType,
		Size:        fileHeader.Size,
		Body:        combinedReader,
	}

	res, err := h.svc.UploadSmallAsset(ctx, dto)
	if err != nil {
		if refused, ok := uploadRefusal(err); ok {
			return response.Error(c, fiber.StatusBadRequest, refused)
		}
		logger.Error("Failed to upload small asset", zap.String("tenant_id", tenantID), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to store uploaded asset")
	}

	return response.Created(c, res)
}

// PresignUpload godoc
// @Summary      Generate pre-signed upload PUT URL
// @Description  Generates a direct-to-MinIO pre-signed PUT URL for large files (for a request body over 10 MB). Files a browser could run (HTML, XML, JavaScript, CSS and similar, by declared type or name) are refused with 400 "this file type is not allowed"
// @Tags         Assets (Upload)
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body body service.PresignUploadDTO true "Upload Request"
// @Success      200 {object} response.APIResponse{data=service.PresignUploadResult}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/upload/presign [post]
func (h *AssetHandler) PresignUpload(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	var req service.PresignUploadDTO
	if err := c.BodyParser(&req); err != nil || req.FileName == "" {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request: file_name is required")
	}
	req.TenantID = tenantID

	largeLimit := h.svc.MaxLargeUploadSize()
	if req.FileSize > largeLimit {
		return response.Error(c, fiber.StatusBadRequest, fmt.Sprintf("File size (%d bytes) exceeds maximum upload limit (%d bytes)", req.FileSize, largeLimit))
	}

	if req.ContentType == "" {
		ext := strings.ToLower(filepath.Ext(req.FileName))
		req.ContentType = defaultContentTypeByExt(ext)
	}

	res, err := h.svc.GeneratePresignedUploadURL(ctx, req)
	if err != nil {
		if refused, ok := uploadRefusal(err); ok {
			return response.Error(c, fiber.StatusBadRequest, refused)
		}
		logger.Error("Failed to presign upload URL", zap.String("tenant_id", tenantID), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to generate presigned upload URL")
	}

	return response.Success(c, res)
}

type initiateMultipartRequest struct {
	FileName    string `json:"file_name"`
	ContentType string `json:"content_type"`
	Visibility  string `json:"visibility"`
	Category    string `json:"category"`
	EntityID    string `json:"entity_id"`
}

// InitiateMultipart godoc
// @Summary      Initiate S3 chunked multipart upload
// @Description  Starts a resumable chunked multipart upload session. Files a browser could run (HTML, XML, JavaScript, CSS and similar, by declared type or name) are refused with 400 "this file type is not allowed"
// @Tags         Assets (Multipart)
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body body initiateMultipartRequest true "Initiate Request"
// @Success      200 {object} response.APIResponse{data=service.InitiateMultipartResult}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/upload/multipart/initiate [post]
func (h *AssetHandler) InitiateMultipart(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	var req initiateMultipartRequest
	if err := c.BodyParser(&req); err != nil || req.FileName == "" {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request: file_name is required")
	}

	if req.ContentType == "" {
		req.ContentType = defaultContentTypeByExt(strings.ToLower(filepath.Ext(req.FileName)))
	}

	res, err := h.svc.InitiateMultipart(ctx, service.InitiateMultipartDTO{
		TenantID:    tenantID,
		FileName:    req.FileName,
		ContentType: req.ContentType,
		Visibility:  req.Visibility,
		Category:    req.Category,
		EntityID:    req.EntityID,
	})
	if err != nil {
		if refused, ok := uploadRefusal(err); ok {
			return response.Error(c, fiber.StatusBadRequest, refused)
		}
		logger.Error("Failed to initiate multipart", zap.String("tenant_id", tenantID), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to initiate multipart upload")
	}

	return response.Success(c, res)
}

type presignPartsRequest struct {
	ObjectKey   string `json:"object_key"`
	Bucket      string `json:"bucket"`
	UploadID    string `json:"upload_id"`
	PartNumbers []int  `json:"part_numbers"`
}

// PresignMultipartParts godoc
// @Summary      Get pre-signed URLs for multipart upload chunks
// @Description  Generates pre-signed PUT URLs for parallel part uploads
// @Tags         Assets (Multipart)
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body body presignPartsRequest true "Presign Parts Request"
// @Success      200 {object} response.APIResponse{data=map[int]string}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/upload/multipart/presign-parts [post]
func (h *AssetHandler) PresignMultipartParts(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	var req presignPartsRequest
	if err := c.BodyParser(&req); err != nil || req.ObjectKey == "" || req.UploadID == "" || len(req.PartNumbers) == 0 {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request: object_key, upload_id, and part_numbers are required")
	}

	urls := make(map[int]string, len(req.PartNumbers))
	for _, pNum := range req.PartNumbers {
		pURL, err := h.svc.PresignPartUpload(ctx, tenantID, req.Bucket, req.ObjectKey, req.UploadID, pNum)
		if err != nil {
			if errors.Is(err, storage.ErrTenantMismatch) {
				return response.Error(c, fiber.StatusForbidden, "Forbidden: asset belongs to another tenant")
			}
			return response.Error(c, fiber.StatusInternalServerError, fmt.Sprintf("Failed to presign part %d", pNum))
		}
		urls[pNum] = pURL
	}

	return response.Success(c, urls)
}

type completeMultipartRequest struct {
	ObjectKey string                     `json:"object_key"`
	Bucket    string                     `json:"bucket"`
	UploadID  string                     `json:"upload_id"`
	Parts     []storage.PartUploadResult `json:"parts"`
}

// CompleteMultipart godoc
// @Summary      Complete multipart upload
// @Description  Commits all uploaded parts and finalizes the asset
// @Tags         Assets (Multipart)
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body body completeMultipartRequest true "Complete Request"
// @Success      200 {object} response.APIResponse{data=service.AssetMetadataDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/upload/multipart/complete [post]
func (h *AssetHandler) CompleteMultipart(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	var req completeMultipartRequest
	if err := c.BodyParser(&req); err != nil || req.ObjectKey == "" || req.UploadID == "" || len(req.Parts) == 0 {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request: object_key, upload_id, and parts are required")
	}

	res, err := h.svc.CompleteMultipart(ctx, tenantID, req.Bucket, req.ObjectKey, req.UploadID, req.Parts)
	if err != nil {
		if errors.Is(err, storage.ErrTenantMismatch) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: asset belongs to another tenant")
		}
		logger.Error("Failed to complete multipart upload", zap.String("tenant_id", tenantID), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to finalize multipart upload")
	}

	return response.Success(c, res)
}

type abortMultipartRequest struct {
	ObjectKey string `json:"object_key"`
	Bucket    string `json:"bucket"`
	UploadID  string `json:"upload_id"`
}

// AbortMultipart godoc
// @Summary      Abort multipart upload
// @Description  Cancels a multipart upload session and cleans up uploaded chunks
// @Tags         Assets (Multipart)
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        body body abortMultipartRequest true "Abort Request"
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/upload/multipart/abort [post]
func (h *AssetHandler) AbortMultipart(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	var req abortMultipartRequest
	if err := c.BodyParser(&req); err != nil || req.ObjectKey == "" || req.UploadID == "" {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request: object_key and upload_id are required")
	}

	if err := h.svc.AbortMultipart(ctx, tenantID, req.Bucket, req.ObjectKey, req.UploadID); err != nil {
		if errors.Is(err, storage.ErrTenantMismatch) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: unauthorized abort")
		}
		logger.Error("Failed to abort multipart", zap.String("tenant_id", tenantID), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to abort multipart upload")
	}

	return response.Success(c, fiber.Map{"message": "multipart upload aborted"})
}

// DeleteAsset godoc
// @Summary      Delete an asset
// @Description  Permanently removes an asset with strict tenant ownership validation
// @Tags         Assets (Management)
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/{filepath} [delete]
func (h *AssetHandler) DeleteAsset(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	objectKey := c.Params("*")
	if objectKey == "" {
		return response.Error(c, fiber.StatusBadRequest, "Missing object key")
	}

	if err := h.svc.DeleteAsset(ctx, tenantID, objectKey); err != nil {
		if errors.Is(err, storage.ErrTenantMismatch) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: asset belongs to another tenant")
		}
		logger.Error("Failed to delete asset", zap.String("tenant_id", tenantID), zap.String("key", objectKey), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to delete asset")
	}

	return response.Success(c, fiber.Map{"message": "asset deleted successfully"})
}

// uploadRefusal returns the message for an upload the size or type rules refused.
func uploadRefusal(err error) (string, bool) {
	switch {
	case errors.Is(err, storage.ErrFileTooLarge):
		return storage.ErrFileTooLarge.Error(), true
	case errors.Is(err, storage.ErrFileTypeNotAllowed):
		return storage.ErrFileTypeNotAllowed.Error(), true
	}
	return "", false
}

// uploadContentType identifies an uploaded file. Sniffing sees only what the bytes show: Office files
// are ZIP containers, so for those and for unknown content the file's extension says what it is.
func uploadContentType(sniffed string, filename string) string {
	if sniffed != "application/zip" && sniffed != "application/octet-stream" {
		return sniffed
	}
	if byExtension := defaultContentTypeByExt(strings.ToLower(filepath.Ext(filename))); byExtension != "application/octet-stream" {
		return byExtension
	}
	return sniffed
}

func defaultContentTypeByExt(ext string) string {
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".mp4":
		return "video/mp4"
	case ".zip":
		return "application/zip"
	case ".csv":
		return "text/csv"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	default:
		return "application/octet-stream"
	}
}
