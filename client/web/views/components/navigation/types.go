package navigation

import (
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// NavItem represents a single sidebar navigation item with active state and badge support.
type NavItem struct {
	ID       string
	Label    string
	Href     string
	Icon     string
	IsActive bool
	Badge    string
}

// BrandInfo configures the sidebar brand header and accent colors.
type BrandInfo struct {
	Title       string
	Subtitle    string
	RoleSlug    string
	IconBg      string
	IconSVGType string
	LogoURL     string // Replaces the icon when set. Must already be validated as safe to render.
}

// UserInfo encapsulates the authenticated user's profile display in the top header.
type UserInfo struct {
	Name     string
	RoleName string
	Avatar   string
	// NotifyPath is the notification settings page of a role that gets pushes (parent, student);
	// empty for other roles, whose menu has no notification item.
	NotifyPath string
}

// NewSuperAdminBrand returns the BrandInfo configured for the Super Admin platform.
func NewSuperAdminBrand(subtitle string) BrandInfo {
	if subtitle == "" {
		subtitle = "Skool Cloud"
	}
	return BrandInfo{
		Title:       "Super Admin",
		Subtitle:    subtitle,
		RoleSlug:    "superadmin",
		IconBg:      "bg-gradient-to-br from-rose-500 to-red-600 shadow-rose-500/20",
		IconSVGType: "server",
	}
}

// NewSuperAdminUser constructs a localized UserInfo for the Super Admin role.
func NewSuperAdminUser(name string, lang string) UserInfo {
	roleName := i18n.T(lang, "role.superadmin")
	if roleName == "" || roleName == "role.superadmin" {
		roleName = "Super Administrator"
	}
	if name == "" {
		name = roleName
	}
	return UserInfo{
		Name:     name,
		RoleName: roleName,
	}
}

// GetAdminNav constructs the navigation items for the School Admin role.
func GetAdminNav(activeID string, lang string) []NavItem {
	items := []NavItem{
		{
			ID:       "overview",
			Label:    i18n.T(lang, "nav.overview"),
			Href:     "/admin",
			Icon:     "grid",
			IsActive: activeID == "overview",
		},
		{
			ID:       "students",
			Label:    i18n.T(lang, "nav.students"),
			Href:     "/admin/students",
			Icon:     "users",
			IsActive: activeID == "students",
		},
		{
			ID:       "teachers",
			Label:    i18n.T(lang, "nav.teachers"),
			Href:     "/admin/teachers",
			Icon:     "briefcase",
			IsActive: activeID == "teachers",
		},
		{
			ID:       "classes",
			Label:    i18n.T(lang, "nav.classes"),
			Href:     "/admin/classes",
			Icon:     "book-open",
			IsActive: activeID == "classes",
		},
		{
			ID:       "attendance",
			Label:    i18n.T(lang, "nav.attendance"),
			Href:     "/admin/attendance",
			Icon:     "clipboard-check",
			IsActive: activeID == "attendance",
		},
		{
			ID:       "settings",
			Label:    i18n.T(lang, "nav.settings"),
			Href:     "/admin/settings",
			Icon:     "cog",
			IsActive: activeID == "settings",
		},
	}
	items = append(items, getOnboardingNav(activeID, lang)...)
	items = append(items, getAdminAcademicNav(activeID, lang)...)
	items = append(items, getAdminTimetableNav(activeID, lang)...)
	items = append(items, getAdminExamsNav(activeID, lang)...)
	items = append(items, getFinanceFeesNav(activeID, lang)...)
	items = append(items, getFinanceInvoicesNav(activeID, lang)...)
	items = append(items, getFinanceDefaultersNav(activeID, lang)...)
	items = append(items, getPayrollSalaryNav(activeID, lang)...)
	items = append(items, getPayrollRunsNav(activeID, lang)...)
	items = append(items, getNoticesNav("admin", activeID, lang)...)
	return items
}

// GetTeacherNav constructs the navigation items for the Teacher role.
func GetTeacherNav(activeID string, lang string) []NavItem {
	items := []NavItem{
		{
			ID:       "overview",
			Label:    i18n.T(lang, "nav.overview"),
			Href:     "/teacher",
			Icon:     "grid",
			IsActive: activeID == "overview",
		},
		{
			ID:       "classes",
			Label:    i18n.T(lang, "nav.myClasses"),
			Href:     "/teacher/classes",
			Icon:     "book-open",
			IsActive: activeID == "classes",
		},
		{
			ID:       "grading",
			Label:    i18n.T(lang, "nav.grading"),
			Href:     "/teacher/grading",
			Icon:     "check-circle",
			IsActive: activeID == "grading",
		},
		{
			ID:       "attendance",
			Label:    i18n.T(lang, "nav.attendance"),
			Href:     "/teacher/attendance",
			Icon:     "clipboard-check",
			IsActive: activeID == "attendance",
		},
		{
			ID:       "schedule",
			Label:    i18n.T(lang, "nav.schedule"),
			Href:     "/teacher/schedule",
			Icon:     "calendar",
			IsActive: activeID == "schedule",
		},
	}
	items = append(items, getTeacherPayslipsNav(activeID, lang)...)
	items = append(items, getNoticesNav("teacher", activeID, lang)...)
	return items
}

// GetStudentNav constructs the navigation items for the Student role.
func GetStudentNav(activeID string, lang string) []NavItem {
	items := []NavItem{
		{
			ID:       "dashboard",
			Label:    i18n.T(lang, "nav.dashboard"),
			Href:     "/student",
			Icon:     "grid",
			IsActive: activeID == "dashboard",
		},
		{
			ID:       "assignments",
			Label:    i18n.T(lang, "nav.assignments"),
			Href:     "/student/assignments",
			Icon:     "document-text",
			IsActive: activeID == "assignments",
		},
		{
			ID:       "courses",
			Label:    i18n.T(lang, "nav.courses"),
			Href:     "/student/courses",
			Icon:     "academic-cap",
			IsActive: activeID == "courses",
		},
		{
			ID:       "grades",
			Label:    i18n.T(lang, "nav.grades"),
			Href:     "/student/grades",
			Icon:     "chart-bar",
			IsActive: activeID == "grades",
		},
		{
			ID:       "schedule",
			Label:    i18n.T(lang, "nav.schedule"),
			Href:     "/student/schedule",
			Icon:     "calendar",
			IsActive: activeID == "schedule",
		},
	}
	return append(items, getNoticesNav("student", activeID, lang)...)
}

// GetParentNav constructs the navigation items for the Parent role.
func GetParentNav(activeID string, lang string) []NavItem {
	items := []NavItem{
		{
			ID:       "dashboard",
			Label:    i18n.T(lang, "nav.dashboard"),
			Href:     "/parent",
			Icon:     "grid",
			IsActive: activeID == "dashboard",
		},
		{
			ID:       "children",
			Label:    i18n.T(lang, "nav.children"),
			Href:     "/parent/children",
			Icon:     "user-group",
			IsActive: activeID == "children",
		},
		{
			ID:       "progress",
			Label:    i18n.T(lang, "nav.progress"),
			Href:     "/parent/progress",
			Icon:     "chart-pie",
			IsActive: activeID == "progress",
		},
		{
			ID:       "tuition",
			Label:    i18n.T(lang, "nav.tuition"),
			Href:     "/parent/tuition",
			Icon:     "credit-card",
			IsActive: activeID == "tuition",
		},
		{
			ID:       "attendance",
			Label:    i18n.T(lang, "nav.attendance"),
			Href:     "/parent/attendance",
			Icon:     "clipboard-check",
			IsActive: activeID == "attendance",
		},
	}
	return append(items, getNoticesNav("parent", activeID, lang)...)
}

// GetSuperAdminNav constructs the navigation items for the Super Admin role.
func GetSuperAdminNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "overview",
			Label:    i18n.T(lang, "nav.systemOverview"),
			Href:     "/superadmin",
			Icon:     "server",
			IsActive: activeID == "overview",
		},
		{
			ID:       "tenants",
			Label:    i18n.T(lang, "nav.tenants"),
			Href:     "/superadmin/tenants",
			Icon:     "library",
			IsActive: activeID == "tenants",
		},
		{
			ID:       "subscriptions",
			Label:    i18n.T(lang, "nav.subscriptions"),
			Href:     "/superadmin/subscriptions",
			Icon:     "credit-card",
			IsActive: activeID == "subscriptions",
		},
		{
			ID:       "logs",
			Label:    i18n.T(lang, "nav.systemLogs"),
			Href:     "/superadmin/logs",
			Icon:     "terminal",
			IsActive: activeID == "logs",
		},
		{
			ID:       "settings",
			Label:    i18n.T(lang, "nav.platformSettings"),
			Href:     "/superadmin/settings",
			Icon:     "cog",
			IsActive: activeID == "settings",
		},
	}
}
