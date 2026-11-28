package handler

import (
	"context"
	"log"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

// ParentChildren renders the children linked to the authenticated guardian (INC1-18).
// @Summary Parent children list
// @Description Renders the parent's linked children from GET /parent/children
// @Tags parent
// @Produce html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Router /parent/children [get]
func (h *PageHandler) ParentChildren(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	props := parent.ChildrenProps{Lang: lang, UserName: userName, SchoolName: schoolName}

	children, err := h.client.ListMyChildren(ctx, c.Cookies("access_token"))
	if err != nil {
		log.Printf("parent children: list children: %v", err)
		props.Failed = true
		return Render(c, parent.Children(props))
	}
	props.Children = make([]parent.ChildCard, 0, len(children))
	for _, child := range children {
		props.Children = append(props.Children, childCard(child))
	}
	return Render(c, parent.Children(props))
}
