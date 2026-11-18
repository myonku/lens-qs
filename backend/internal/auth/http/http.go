// Package authhttp 提供认证与用户管理的 HTTP 接口。
package authhttp

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/myonku/lens-qs-api/internal/auth"
	"github.com/myonku/lens-qs-api/internal/middleware"
	"github.com/myonku/lens-qs-api/internal/pkg/httpx"
	"github.com/myonku/lens-qs-api/internal/users"
)

// Handler 聚合认证与用户接口。
type Handler struct {
	svc          *auth.Service
	users        *users.Store
	cookieName   string
	cookieSecure bool
}

// New 构造 Handler。
func New(svc *auth.Service, userStore *users.Store, cookieName string, cookieSecure bool) *Handler {
	return &Handler{svc: svc, users: userStore, cookieName: cookieName, cookieSecure: cookieSecure}
}

// RegisterPublic 注册无需登录的接口。
func (h *Handler) RegisterPublic(r *gin.RouterGroup) {
	r.POST("/auth/login", h.login)
}

// RegisterAuthed 注册需要登录的接口。
// 用户管理使用管理员权限；检验业务另按 account_type 隔离。
func (h *Handler) RegisterAuthed(r *gin.RouterGroup) {
	r.POST("/auth/logout", h.logout)
	r.GET("/auth/me", h.me)
	r.POST("/auth/change-password", h.changePassword)

	admin := r.Group("/users", middleware.AdminOnly())
	admin.GET("", h.listUsers)
	admin.POST("", h.createUser)
	admin.PATCH("/:id", h.updateUser)
}

type loginReq struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func (h *Handler) login(c *gin.Context) {
	var req loginReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	res, err := h.svc.Login(c.Request.Context(), req.Username, req.Password, c.ClientIP(), c.GetHeader("User-Agent"))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	h.setCookie(c, res.Token)
	httpx.OK(c, gin.H{
		"token":        res.Token,
		"expires_at":   res.ExpiresAt,
		"user":         res.User,
		"account_type": res.User.AccountType, "submission_inspection_kind": res.User.AccountType,
		"is_admin":     res.User.IsAdmin,
		"is_read_only": res.User.IsReadOnly,
	})
}

func (h *Handler) logout(c *gin.Context) {
	raw, e := io.ReadAll(io.LimitReader(c.Request.Body, 1))
	if e != nil || len(raw) > 0 {
		httpx.Fail(c, httpx.BadRequest("退出接口不接受正文"))
		return
	}
	token := middleware.TokenFromRequest(c, h.cookieName)
	if err := h.svc.Logout(c.Request.Context(), token); err != nil {
		httpx.Fail(c, err)
		return
	}
	h.clearCookie(c)
	httpx.OK(c, gin.H{"logged_out": true})
}

func (h *Handler) me(c *gin.Context) {
	u, err := h.users.GetByID(c.Request.Context(), middleware.CurrentUserID(c))
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if u == nil {
		httpx.Fail(c, httpx.NotFound("用户不存在"))
		return
	}
	httpx.OK(c, gin.H{"user": u, "is_admin": u.IsAdmin, "is_read_only": u.IsReadOnly, "account_type": u.AccountType, "submission_inspection_kind": u.AccountType})
}

type changePwdReq struct {
	OldPassword string `json:"old_password" binding:"required"`
	NewPassword string `json:"new_password" binding:"required"`
}

func (h *Handler) changePassword(c *gin.Context) {
	var req changePwdReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	if err := h.svc.ChangePassword(c.Request.Context(), middleware.CurrentUserID(c), req.OldPassword, req.NewPassword); err != nil {
		httpx.Fail(c, err)
		return
	}
	h.clearCookie(c)
	httpx.OK(c, gin.H{"changed": true, "note": "密码已修改，原会话已全部失效，请重新登录"})
}

func (h *Handler) listUsers(c *gin.Context) {
	if err := httpx.Query(c, "keyword", "page", "page_size"); err != nil {
		httpx.Fail(c, err)
		return
	}
	page, size, err := httpx.Pagination(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	list, total, err := h.users.List(c.Request.Context(), c.Query("keyword"), (page-1)*size, size)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, httpx.NewPage(list, total, page, size))
}

type createUserReq struct {
	OperationID  *string                `json:"operation_id"`
	OperationIDs []string               `json:"operation_ids"`
	AccountType  httpx.Optional[string] `json:"account_type"`
	Username     string                 `json:"username" binding:"required"`
	Password     string                 `json:"password" binding:"required"`
	DisplayName  httpx.Optional[string] `json:"display_name"`
	EmployeeNo   *string                `json:"employee_no"`
	Department   *string                `json:"department"`
	IsAdmin      httpx.Optional[bool]   `json:"is_admin"`
	IsReadOnly   httpx.Optional[bool]   `json:"is_read_only"`
}

func (h *Handler) createUser(c *gin.Context) {
	var req createUserReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	if req.DisplayName.Set && req.DisplayName.Value == nil || req.IsAdmin.Set && req.IsAdmin.Value == nil {
		httpx.Fail(c, httpx.BadRequest("display_name/is_admin cannot be null"))
		return
	}
	if req.IsReadOnly.Set && req.IsReadOnly.Value == nil {
		httpx.Fail(c, httpx.BadRequest("is_read_only cannot be null"))
		return
	}
	name := ""
	admin := false
	if req.DisplayName.Value != nil {
		name = *req.DisplayName.Value
	}
	if req.IsAdmin.Value != nil {
		admin = *req.IsAdmin.Value
	}
	nullable := func(value *string) *string {
		if value == nil {
			return nil
		}
		return optString(*value)
	}
	accountType := "NORMAL"
	if req.AccountType.Set {
		if req.AccountType.Value == nil {
			httpx.Fail(c, httpx.BadRequest("account_type cannot be null"))
			return
		}
		accountType = *req.AccountType.Value
		if accountType != "NORMAL" && accountType != "SAMPLING" {
			httpx.Fail(c, httpx.Validation("非法 account_type", nil))
			return
		}
	}
	u, err := h.users.Create(c.Request.Context(), users.CreateInput{
		AccountType:   accountType,
		OperationID:   req.OperationID,
		OperationIDs:  req.OperationIDs,
		Username:      req.Username,
		Password:      req.Password,
		DisplayName:   name,
		EmployeeNo:    nullable(req.EmployeeNo),
		Department:    nullable(req.Department),
		IsAdmin:       admin,
		IsReadOnly:    req.IsReadOnly.Value != nil && *req.IsReadOnly.Value,
		MustChangePwd: false,
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.Created(c, u)
}

type updateUserReq struct {
	OperationID  httpx.Optional[string]   `json:"operation_id"`
	OperationIDs httpx.Optional[[]string] `json:"operation_ids"`
	AccountType  httpx.Optional[string]   `json:"account_type"`
	DisplayName  httpx.Optional[string]   `json:"display_name"`
	EmployeeNo   httpx.Optional[string]   `json:"employee_no"`
	Department   httpx.Optional[string]   `json:"department"`
	IsAdmin      httpx.Optional[bool]     `json:"is_admin"`
	IsReadOnly   httpx.Optional[bool]     `json:"is_read_only"`
	Status       httpx.Optional[string]   `json:"status"`
	Password     httpx.Optional[string]   `json:"password"`
}

func (h *Handler) updateUser(c *gin.Context) {
	var req updateUserReq
	if err := httpx.BindJSON(c, &req); err != nil {
		httpx.Fail(c, err)
		return
	}
	if req.IsReadOnly.Set && req.IsReadOnly.Value == nil {
		httpx.Fail(c, httpx.BadRequest("is_read_only cannot be null"))
		return
	}
	if !req.OperationID.Set && !req.OperationIDs.Set && !req.AccountType.Set && !req.DisplayName.Set && !req.EmployeeNo.Set && !req.Department.Set && !req.IsAdmin.Set && !req.IsReadOnly.Set && !req.Status.Set && !req.Password.Set ||
		req.AccountType.Set && req.AccountType.Value == nil || req.DisplayName.Set && req.DisplayName.Value == nil || req.IsAdmin.Set && req.IsAdmin.Value == nil || req.Status.Set && req.Status.Value == nil || req.Password.Set && req.Password.Value == nil {
		httpx.Fail(c, httpx.BadRequest("empty patch or invalid null"))
		return
	}
	targetID := c.Param("id")
	u, err := h.users.Update(c.Request.Context(), targetID, users.UpdateInput{AccountType: req.AccountType.Value,
		OperationID:  req.OperationID,
		OperationIDs: req.OperationIDs,
		DisplayName:  req.DisplayName.Value,
		EmployeeNo:   req.EmployeeNo,
		Department:   req.Department,
		IsAdmin:      req.IsAdmin.Value,
		IsReadOnly:   req.IsReadOnly.Value,
		Status:       req.Status.Value,
		Password:     req.Password.Value,
	})
	if err != nil {
		httpx.Fail(c, err)
		return
	}

	httpx.OK(c, u)
}

func (h *Handler) setCookie(c *gin.Context, token string) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(h.cookieName, token, 12*3600, "/", "", h.cookieSecure, true)
}

func (h *Handler) clearCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(h.cookieName, "", -1, "/", "", h.cookieSecure, true)
}

func pageParams(c *gin.Context) (page, size int) {
	page, size = 1, 20
	if n, err := strconv.Atoi(c.Query("page")); err == nil && n > 0 {
		page = n
	}
	if n, err := strconv.Atoi(c.Query("page_size")); err == nil && n > 0 && n <= 100 {
		size = n
	}
	return page, size
}

func optString(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
