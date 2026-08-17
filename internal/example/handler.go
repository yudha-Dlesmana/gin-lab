package example

import (
	"gin-boilerplate/internal/http/bind"
	"gin-boilerplate/internal/http/response"
	"strconv"

	"github.com/gin-gonic/gin"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

type Handler struct {
	svc *Service
}

func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// @Summary	Create an example
// @Tags		examples
// @Accept		json
// @Produce		json
// @Param		request	body		CreateRequest	true	"payload"
// @Success		201		{object}	Response
// @Security 	BearerAuth
// @Router		/api/v1/examples [post]
func (h *Handler) Create(c *gin.Context) {
	var req CreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	res, err := h.svc.Create(c.Request.Context(), req)
	if err != nil {
		response.Error(c, err)
		return
	}

	response.Created(c, res)
}

// @Summary	List examples
// @Tags		examples
// @Produce		json
// @Param		page	query		int	false	"1-based page number"
// @Param		size	query		int	false	"page size, capped at 100"
// @Success		200		{array}		Response
// @Router		/api/v1/examples [get]
func (h *Handler) List(c *gin.Context) {
	page, size := pagination(c)
	items, total, err := h.svc.List(c.Request.Context(), (page-1)*size, size)
	if err != nil {
		response.Error(c, err)
		return
	}

	response.Paginated(c, items, response.Meta{Page: page, Size: size, Total: total})
}

// @Summary	Get one example
// @Tags		examples
// @Produce		json
// @Param		id	path		string	true	"example id"
// @Success		200	{object}	Response
// @Router		/api/v1/examples/{id} [get]
func (h *Handler) Get(c *gin.Context) {
	res, err := h.svc.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, res)
}

// @Summary	Update an example
// @Tags		examples
// @Accept		json
// @Produce		json
// @Param		id		path		string			true	"example id"
// @Param		request	body		UpdateRequest	true	"payload"
// @Success		200		{object}	Response
// @Security 	BearerAuth
// @Router		/api/v1/examples/{id} [put]
func (h *Handler) Update(c *gin.Context) {
	var req UpdateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	res, err := h.svc.Update(c.Request.Context(), c.Param("id"), req)
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, res)
}

// @Summary	Delete an example
// @Tags		examples
// @Param		id	path	string	true	"example id"
// @Success		204
// @Security 	BearerAuth
// @Router		/api/v1/examples/{id} [delete]
func (h *Handler) Delete(c *gin.Context) {
	if err := h.svc.Delete(c.Request.Context(), c.Param("id")); err != nil {
		response.Error(c, err)
		return
	}

	response.NoContent(c)
}

// @Summary	Upload an avatar
// @Tags		examples
// @Accept		multipart/form-data
// @Produce		json
// @Param		id		path		string	true	"example id"
// @Param		avatar	formData	file	true	"image, at most 2 MiB"
// @Success		200		{object}	Response
// @Security 	BearerAuth
// @Router		/api/v1/examples/{id}/ava [put]
func (h *Handler) SetAva(c *gin.Context) {
	fh, err := c.FormFile("avatar")
	if err != nil {
		response.Error(c, bind.Error(err))
		return
	}

	res, err := h.svc.SetAva(c.Request.Context(), c.Param("id"), fh)
	if err != nil {
		response.Error(c, err)
		return
	}

	response.OK(c, res)
}

func pagination(c *gin.Context) (page, size int) {
	page, err := strconv.Atoi(c.Query("page"))
	if err != nil || page < 1 {
		page = 1
	}

	size, err = strconv.Atoi(c.Query("size"))
	if err != nil || size < 1 {
		size = defaultPageSize
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	return page, size
}
