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
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/storage"
	"go.uber.org/zap"
)

// AssetHandler handles asset uploads, downloads, and presigned ticket requests.
type AssetHandler struct {
	svc *service.AssetService
}

func NewAssetHandler(svc *service.AssetService) *AssetHandler {
	return &AssetHandler{svc: svc}
}

// RegisterRoutes mounts asset endpoints on the fiber router.
func (h *AssetHandler) RegisterRoutes(router fiber.Router) {
	assets := router.Group("/assets")

	// Public asset delivery (bypasses JWT): /public/<tenantId>/<path> is tenant-scoped, while
	// /public/<file> reads a shared object at the public bucket root.
	assets.Get("/public/*", h.GetPublicAsset)

	// Protected asset endpoints: staff only (C-09). No portal feature uses files in increment 1,
	// so PARENT and STUDENT are refused before any key, body or object is looked at.
	assets.Get("/private/*", requireStaffRole, h.GetPrivateAsset)
	assets.Post("/private/presign-download", requireStaffRole, h.PresignDownload)
	assets.Post("/upload", requireStaffRole, h.UploadSmallAsset)
	assets.Post("/upload/presign", requireStaffRole, h.PresignUpload)
	assets.Post("/upload/multipart/initiate", requireStaffRole, h.InitiateMultipart)
	assets.Post("/upload/multipart/presign-parts", requireStaffRole, h.PresignMultipartParts)
	assets.Post("/upload/multipart/complete", requireStaffRole, h.CompleteMultipart)
	assets.Post("/upload/multipart/abort", requireStaffRole, h.AbortMultipart)
	assets.Delete("/*", requireStaffRole, h.DeleteAsset)
}

// errAssetForbidden is the one generic answer every refused role gets (C-10): it names no key,
// tenant or file.
var errAssetForbidden = apperr.New("Forbidden")

// assetStaffRoles may use the protected asset routes. Anything else, including PARENT, STUDENT
// and a missing role, is refused (deny by default).
var assetStaffRoles = map[rbac.Role]bool{
	rbac.RoleSuperAdmin:  true,
	rbac.RoleSchoolAdmin: true,
	rbac.RoleTeacher:     true,
}

// IsStaffRole reports whether a verified role may use the protected asset routes.
func IsStaffRole(role rbac.Role) bool {
	return assetStaffRoles[role]
}

// requireStaffRole refuses every caller whose verified role is not a staff role (C-09).
func requireStaffRole(c *fiber.Ctx) error {
	if !IsStaffRole(middleware.UserRole(c)) {
		return response.FromError(c, fiber.StatusForbidden, errAssetForbidden)
	}
	return c.Next()
}

// setDeliveryHeaders sets the headers every asset delivery carries. nosniff stops a browser from
// reading a file as a type other than the one stated; an SVG can carry script, so it also gets a
// CSP that forbids running or loading anything when it is opened directly (C-15, DR-8).
func setDeliveryHeaders(c *fiber.Ctx, contentType string, objectKey string) {
	c.Set("Content-Type", contentType)
	c.Set("X-Content-Type-Options", "nosniff")
	if isSVG(contentType, objectKey) {
		c.Set("Content-Security-Policy", "default-src 'none'")
	}
}

// isSVG reports whether a delivery is SVG by its stored type or, when that is missing or generic,
// by its extension.
func isSVG(contentType string, objectKey string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	if strings.EqualFold(strings.TrimSpace(mediaType), "image/svg+xml") {
		return true
	}
	return strings.EqualFold(filepath.Ext(objectKey), ".svg")
}

// GetPublicAsset godoc
// @Summary      Stream public asset
// @Description  Retrieves public school branding, logos, and avatars with caching headers
// @Tags         Assets (Public)
// @Produce      octet-stream
// @Param        filepath path string true "Tenant ID and file path (e.g. tenant-x/branding/logo.png), or a single shared root file name (e.g. school-logo.png)"
// @Success      200 {file} binary
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/public/{filepath} [get]
func (h *AssetHandler) GetPublicAsset(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	relativePath := strings.TrimPrefix(c.Params("*"), "/")
	if relativePath == "" {
		return response.Error(c, fiber.StatusBadRequest, "asset path is required")
	}

	var reader io.ReadCloser
	var info storage.ObjectInfo
	var err error
	tenantID, tenantPath, scoped := strings.Cut(relativePath, "/")
	if scoped {
		reader, info, err = h.svc.GetPublicAssetStream(ctx, tenantID, tenantPath)
	} else {
		reader, info, err = h.svc.GetSharedPublicAssetStream(ctx, relativePath)
	}
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotFound) {
			return response.Error(c, fiber.StatusNotFound, "Asset not found")
		}
		if errors.Is(err, storage.ErrInvalidObjectKey) {
			return response.Error(c, fiber.StatusBadRequest, "invalid asset path")
		}
		logger.Error("Failed to fetch public asset", zap.String("path", relativePath), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to stream public asset")
	}

	setDeliveryHeaders(c, info.ContentType, relativePath)
	c.Set("Content-Length", strconv.FormatInt(info.Size, 10))
	c.Set("ETag", info.ETag)
	c.Set("Cache-Control", "public, max-age=86400, stale-while-revalidate=3600")

	if match := c.Get("If-None-Match"); match != "" && match == info.ETag {
		_ = reader.Close()
		return c.SendStatus(fiber.StatusNotModified)
	}

	defer reader.Close()
	_, copyErr := io.Copy(c.Response().BodyWriter(), reader)
	return copyErr
}

// GetPrivateAsset godoc
// @Summary      Stream private asset
// @Description  Streams a tenant-isolated private asset with Range request support
// @Tags         Assets (Private)
// @Produce      octet-stream
// @Security     BearerAuth
// @Success      200 {file} binary
// @Success      206 {file} binary
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /assets/private/{filepath} [get]
func (h *AssetHandler) GetPrivateAsset(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusUnauthorized, "Missing tenant identification")
	}

	rawPath := c.Params("*")
	objectKey := strings.TrimPrefix(strings.TrimPrefix(rawPath, "/"), "private/")

	// Parse Range header if present
	var start, end int64
	rangeHeader := c.Get("Range")
	if after, ok0 := strings.CutPrefix(rangeHeader, "bytes="); ok0 {
		parts := strings.Split(after, "-")
		if len(parts) == 2 {
			if s, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
				start = s
			}
			if e, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
				end = e
			}
		}
	}

	reader, info, err := h.svc.GetPrivateAssetStream(ctx, tenantID, objectKey, start, end)
	if err != nil {
		if errors.Is(err, storage.ErrTenantMismatch) {
			return response.Error(c, fiber.StatusForbidden, "Forbidden: asset belongs to another tenant")
		}
		if errors.Is(err, storage.ErrObjectNotFound) {
			return response.Error(c, fiber.StatusNotFound, "Private asset not found")
		}
		logger.Error("Failed to fetch private asset", zap.String("tenant_id", tenantID), zap.String("key", objectKey), zap.Error(err))
		return response.Error(c, fiber.StatusInternalServerError, "Failed to stream private asset")
	}

	setDeliveryHeaders(c, info.ContentType, objectKey)
	c.Set("ETag", info.ETag)
	c.Set("Accept-Ranges", "bytes")

	if rangeHeader != "" && end > start {
		c.Status(fiber.StatusPartialContent)
		c.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, info.Size))
		c.Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	} else {
		c.Set("Content-Length", strconv.FormatInt(info.Size, 10))
	}

	defer reader.Close()
	_, copyErr := io.Copy(c.Response().BodyWriter(), reader)
	return copyErr
}

type presignDownloadRequest struct {
	ObjectKey string `json:"object_key"`
}

// PresignDownload godoc
// @Summary      Generate pre-signed download URL
// @Description  Generates a time-limited pre-signed GET URL for direct browser download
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
// @Description  Uploads an asset directly via multipart/form-data through the API Gateway. The limit is for the whole request body, so the file itself must be slightly smaller; larger files use a pre-signed URL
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
// @Description  Generates a direct-to-MinIO pre-signed PUT URL for large files (for a request body over 10 MB)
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
// @Description  Starts a resumable chunked multipart upload session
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
