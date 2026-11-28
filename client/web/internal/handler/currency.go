package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
)

// SchoolCurrency retrieves the current school's currency from the gateway once per request,
// memoizing the result in c.Locals("schoolCurrency"). On error, returns an error without guessing a currency.
func (h *PageHandler) SchoolCurrency(c *fiber.Ctx) (string, error) {
	return h.schoolCurrency(c)
}

func (h *PageHandler) schoolCurrency(c *fiber.Ctx) (string, error) {
	if val, ok := c.Locals("schoolCurrency").(string); ok && val != "" {
		return val, nil
	}

	token := c.Cookies("access_token")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	currency, err := h.client.GetSchoolCurrency(ctx, token)
	if err != nil {
		return "", err
	}
	c.Locals("schoolCurrency", currency)
	return currency, nil
}
