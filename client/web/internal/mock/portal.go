package mock

import (
	"net/http"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Parent, student and teacher portal endpoints for offline UI development and the 390 px phone
// check (client/web/test/responsive). Every read answers from one small fixed family: a parent with
// two children, the first of whom is also the signed-in student. Remarks are deliberately long so
// the phone layouts are checked with text that has to wrap.

const (
	mockChildID   = "stu-1"
	mockSiblingID = "stu-2"
	mockMidtermID = "exm-mid-1"
	mockFinalID   = "exm-final-1"
	mockPayslipID = "ps-2026-10"
)

var mockPortalChildren = []domain.PortalStudent{
	{ID: mockChildID, AdmissionNumber: "ADM-2026-001", FirstName: "Alex", LastName: "Morgan", Gender: "MALE", DateOfBirth: "2011-04-12", ClassName: "Grade 10", SectionName: "Section A", RollNumber: "07", Status: "ENROLLED"},
	{ID: mockSiblingID, AdmissionNumber: "ADM-2026-014", FirstName: "Sophia", LastName: "Morgan", Gender: "FEMALE", DateOfBirth: "2014-09-30", ClassName: "Grade 7", SectionName: "Section B", RollNumber: "21", Status: "ENROLLED"},
}

func mockPortalAttendance(studentID string) domain.PortalAttendanceView {
	return domain.PortalAttendanceView{
		Stats: &domain.PortalAttendanceStats{
			StudentID: studentID, TotalDaysRecorded: 42, PresentDays: 37, AbsentDays: 2, LateDays: 2, ExcusedDays: 1,
			AttendancePercentage: 88.1,
		},
		Records: []domain.PortalAttendanceRecord{
			{ID: "att-1", Date: "2026-11-27", Status: "PRESENT", ArrivalTime: "07:02"},
			{ID: "att-2", Date: "2026-11-26", Status: "LATE", ArrivalTime: "07:41", Remarks: "Arrived after the first bell because the school bus was delayed by road works on Norodom Boulevard"},
			{ID: "att-3", Date: "2026-11-25", Status: "ABSENT", Remarks: "No message from the family"},
			{ID: "att-4", Date: "2026-11-24", Status: "EXCUSED", ExcuseReason: "Medical appointment", Remarks: "Doctor's note handed to the class teacher"},
			{ID: "att-5", Date: "2026-11-21", Status: "PRESENT", ArrivalTime: "06:58"},
		},
	}
}

func mockPortalHomework() []domain.PortalHomeworkItem {
	due := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
	submitted := time.Date(2026, 11, 20, 18, 30, 0, 0, time.UTC)
	graded := submitted.Add(48 * time.Hour)
	marks := 17.0
	return []domain.PortalHomeworkItem{
		{Assignment: &domain.PortalAssignment{ID: "asg-1", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា", TeacherName: "Michael Chen", Title: "Quadratic equations: exercises 4.1 to 4.6", Description: "Show every step of your working.", DueDate: due, MaxMarks: 20, Status: "PUBLISHED"}},
		{
			Assignment: &domain.PortalAssignment{ID: "asg-2", SubjectName: "Physics", TeacherName: "Sarah Jenkins", Title: "Lab report: measuring the acceleration due to gravity with a pendulum", DueDate: submitted.Add(-24 * time.Hour), MaxMarks: 20, Status: "PUBLISHED"},
			Submission: &domain.PortalSubmission{ID: "sub-2", AssignmentID: "asg-2", StudentID: mockChildID, SubmittedAt: submitted, Status: "GRADED", MarksObtained: &marks, MaxMarks: 20, Feedback: "Clear method and a careful error analysis; label the axes on the second graph.", GradedBy: "Sarah Jenkins", GradedAt: &graded},
		},
		{
			Assignment: &domain.PortalAssignment{ID: "asg-3", SubjectName: "Khmer Literature", SubjectNameKm: "អក្សរសិល្ប៍ខ្មែរ", TeacherName: "Sok Dara", Title: "Essay on a chosen poem", DueDate: due.Add(72 * time.Hour), MaxMarks: 10, Status: "PUBLISHED"},
			Submission: &domain.PortalSubmission{ID: "sub-3", AssignmentID: "asg-3", StudentID: mockChildID, SubmittedAt: submitted, Status: "SUBMITTED", SubmissionText: "Draft attached."},
		},
	}
}

var mockPortalExams = []domain.PortalExam{
	{ID: mockMidtermID, AcademicYearID: "ay-2026", TermID: "term-1", Name: "Semester 1 Midterm", ExamType: "MIDTERM", StartDate: "2026-10-12", EndDate: "2026-10-16", Status: "PUBLISHED"},
	{ID: mockFinalID, AcademicYearID: "ay-2026", TermID: "term-1", Name: "Semester 1 Final", ExamType: "FINAL", StartDate: "2026-12-14", EndDate: "2026-12-18", Status: "PUBLISHED"},
}

func mockPortalResults(studentID string, examID string) []domain.PortalExamResult {
	row := func(id string, subject string, subjectKm string, marks float64, grade string, remark string) domain.PortalExamResult {
		return domain.PortalExamResult{
			ID: id, ExamID: examID, StudentID: studentID, RollNumber: "07", SubjectID: "sub-" + id, SubjectName: subject, SubjectNameKm: subjectKm,
			MarksObtained: marks, MaxMarks: 20, Percentage: marks * 5, Grade: grade, IsPassed: marks >= 10, Remarks: remark,
		}
	}
	return []domain.PortalExamResult{
		row("r1", "Mathematics", "គណិតវិទ្យា", 17, "A", "Strong algebra; revise geometry proofs before the final"),
		row("r2", "Physics", "", 15.5, "B", ""),
		row("r3", "Khmer Literature", "អក្សរសិល្ប៍ខ្មែរ", 12, "C", "Essays need a clearer structure and more quotations from the text"),
		row("r4", "English as a Foreign Language", "ភាសាអង់គ្លេសជាភាសាបរទេស", 18, "A", ""),
	}
}

func mockPortalReportCard(studentID string, examID string) domain.PortalReportCard {
	subjects := make([]domain.PortalSubjectScoreReport, 0, 4)
	var total float64
	for _, r := range mockPortalResults(studentID, examID) {
		total += r.MarksObtained
		subjects = append(subjects, domain.PortalSubjectScoreReport{
			SubjectID: r.SubjectID, SubjectName: r.SubjectName, SubjectNameKm: r.SubjectNameKm, MarksObtained: r.MarksObtained, MaxMarks: r.MaxMarks,
			Percentage: r.Percentage, Grade: r.Grade, IsPassed: r.IsPassed, TeacherRemark: r.Remarks,
		})
	}
	return domain.PortalReportCard{
		ExamID: examID, ExamName: "Semester 1 Midterm", AcademicYearID: "ay-2026", StudentID: studentID, StudentName: "Alex Morgan",
		RollNumber: "07", ClassName: "Grade 10", SectionName: "Section A", Subjects: subjects,
		TotalMarksObtained: total, TotalMaxMarks: 80, OverallPercentage: total / 80 * 100, OverallGPA: 3.4, OverallGrade: "B",
		ClassRank: 5, TotalClassStudents: 32, AttendancePercentage: 88.1,
		PrincipalRemarks: "A steady term. Alex works well in class and should keep up the reading plan over the holiday.",
	}
}

var mockPortalInvoices = []domain.PortalInvoice{
	{
		ID: "inv-2026-11", PeriodLabel: "November 2026", IssueDate: "2026-11-01", DueDate: "2026-11-15",
		LineItems: []domain.PortalInvoiceLine{
			{FeeHeadType: "TUITION", Description: "Monthly tuition", Amount: 120, NetAmount: 120},
			{FeeHeadType: "TRANSPORT", Description: "School bus, route 3", Amount: 25, DiscountAmount: 5, NetAmount: 20},
		},
		SubTotal: 145, DiscountTotal: 5, TotalAmount: 140, AmountPaid: 60, AmountDue: 80, Status: "PARTIALLY_PAID",
	},
	{
		ID: "inv-2026-10", PeriodLabel: "October 2026", IssueDate: "2026-10-01", DueDate: "2026-10-15",
		LineItems: []domain.PortalInvoiceLine{{FeeHeadType: "TUITION", Description: "Monthly tuition", Amount: 120, NetAmount: 120}},
		SubTotal:  120, TotalAmount: 120, AmountPaid: 120, Status: "PAID",
	},
}

func mockPortalPayslips() []domain.Payslip {
	created := time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)
	return []domain.Payslip{{
		ID: mockPayslipID, PayrollRunID: "run-2026-10", StaffID: "staff-1", StaffName: "Sarah Jenkins", EmployeeCode: "EMP-001",
		Department: "Science", Designation: "Senior Teacher", PeriodLabel: "October 2026", BaseSalary: 900,
		LineItems: []domain.PayslipLineItem{
			{Category: domain.LineItemAllowance, Name: "Head of department allowance", Amount: 80},
			{Category: domain.LineItemDeduction, Name: "Social security (NSSF)", Amount: 18},
		},
		GrossAmount: 980, TotalAdditions: 80, TotalDeductions: 18, NetAmount: 962, Status: domain.PayrollRunStatusPaid,
		BankName: "Demo Bank", BankAccountHolderName: "Sarah Jenkins", BankAccountNumber: "000 123 456",
		CreatedAt: created, UpdatedAt: created,
	}}
}

// servePortal answers the parent, student and staff payslip reads and the school currency, reporting
// whether it did.
func servePortal(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/attendance/batch" {
		writeMockData(w, http.StatusOK, domain.AttendanceBatchResult{TotalProcessed: len(mockAttendanceRoster("", "").Students)}, nil)
		return true
	}
	if r.Method != http.MethodGet {
		return false
	}
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")

	switch {
	case path == "/academic/teachers/me/dashboard":
		writeMockData(w, http.StatusOK, mockTeacherDashboard(), nil)
	case path == "/academic/teachers/me/scope":
		writeMockData(w, http.StatusOK, mockTeacherScope(), nil)
	case path == "/academic/timetable/teachers/me":
		writeMockData(w, http.StatusOK, mockTeacherSchedule(), nil)
	case path == "/attendance/roster":
		writeMockData(w, http.StatusOK, mockAttendanceRoster(r.URL.Query().Get("class_id"), r.URL.Query().Get("section_id")), nil)
	case path == "/assignments":
		writeMockData(w, http.StatusOK, mockTeacherAssignments(), nil)
	case len(parts) == 2 && parts[0] == "assignments":
		for _, a := range mockTeacherAssignments() {
			if a.ID == parts[1] {
				writeMockData(w, http.StatusOK, a, nil)
				return true
			}
		}
		writeMockNotFound(w)
	case len(parts) == 3 && parts[0] == "assignments" && parts[2] == "submissions":
		writeMockData(w, http.StatusOK, mockTeacherSubmissions(parts[1]), nil)
	case path == "/staff/payslips":
		writeMockData(w, http.StatusOK, mockPortalPayslips(), nil)
	case len(parts) == 3 && parts[0] == "staff" && parts[1] == "payslips":
		for _, p := range mockPortalPayslips() {
			if p.ID == parts[2] {
				writeMockData(w, http.StatusOK, p, nil)
				return true
			}
		}
		writeMockNotFound(w)
	case path == "/tenants/me/currency":
		mockSchoolMu.Lock()
		zone := mockSchool.Regional.Timezone
		mockSchoolMu.Unlock()
		writeMockData(w, http.StatusOK, map[string]string{"currency": "USD", "timezone": zone}, nil)
	case path == "/parent/children":
		writeMockData(w, http.StatusOK, mockPortalChildren, nil)
	case len(parts) >= 3 && parts[0] == "parent" && parts[1] == "children":
		serveChild(w, parts[2], parts[3:])
	case path == "/student/me":
		writeMockData(w, http.StatusOK, mockPortalChildren[0], nil)
	case len(parts) >= 2 && parts[0] == "student":
		serveChild(w, mockChildID, parts[1:])
	default:
		return false
	}
	return true
}

// serveChild answers one child's resource: rest is the path after the child (empty for the profile).
func serveChild(w http.ResponseWriter, studentID string, rest []string) {
	var child *domain.PortalStudent
	for i := range mockPortalChildren {
		if mockPortalChildren[i].ID == studentID {
			child = &mockPortalChildren[i]
		}
	}
	if child == nil {
		writeMockNotFound(w)
		return
	}
	switch {
	case len(rest) == 0:
		writeMockData(w, http.StatusOK, child, nil)
	case len(rest) == 1 && rest[0] == "attendance":
		writeMockData(w, http.StatusOK, mockPortalAttendance(studentID), nil)
	case len(rest) == 1 && rest[0] == "homework":
		writeMockData(w, http.StatusOK, mockPortalHomework(), nil)
	case len(rest) == 3 && rest[0] == "homework" && rest[2] == "submission":
		for _, item := range mockPortalHomework() {
			if item.Assignment.ID == rest[1] && item.Submission != nil {
				writeMockData(w, http.StatusOK, item.Submission, nil)
				return
			}
		}
		writeMockNotFound(w)
	case len(rest) == 1 && rest[0] == "exams":
		writeMockData(w, http.StatusOK, mockPortalExams, nil)
	case len(rest) == 3 && rest[0] == "exams" && rest[2] == "results" && isMockExam(rest[1]):
		writeMockData(w, http.StatusOK, mockPortalResults(studentID, rest[1]), nil)
	case len(rest) == 2 && rest[0] == "report-cards" && isMockExam(rest[1]):
		writeMockData(w, http.StatusOK, mockPortalReportCard(studentID, rest[1]), nil)
	case len(rest) == 1 && rest[0] == "invoices":
		writeMockData(w, http.StatusOK, mockPortalInvoices, nil)
	case len(rest) == 2 && rest[0] == "invoices":
		for _, inv := range mockPortalInvoices {
			if inv.ID == rest[1] {
				writeMockData(w, http.StatusOK, inv, nil)
				return
			}
		}
		writeMockNotFound(w)
	default:
		writeMockNotFound(w)
	}
}

func isMockExam(examID string) bool {
	for _, e := range mockPortalExams {
		if e.ID == examID {
			return true
		}
	}
	return false
}

func mockTeacherAssignments() []domain.TeacherAssignment {
	return []domain.TeacherAssignment{
		{
			ID: "asg-1", ClassID: "cls-1", ClassName: "Grade 10", SectionName: "A", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា",
			Title: "Quadratic equations: exercises 4.1 to 4.6", DueDate: time.Now().Add(48 * time.Hour),
			MaxMarks: 20, Status: "PUBLISHED", SubmittedCount: 3, LateCount: 1, GradedCount: 1,
		},
	}
}

func mockTeacherSubmissions(assignmentID string) []domain.TeacherSubmission {
	marks := 18.0
	return []domain.TeacherSubmission{
		{
			ID: "sub-1", AssignmentID: assignmentID, StudentName: "Alex Student",
			SubmittedAt: time.Now().Add(-2 * time.Hour), SubmissionText: "Worked exercises 4.1-4.6.",
			SubmissionFileURL: "https://example.com/work.pdf", Status: "GRADED",
			MarksObtained: &marks, MaxMarks: 20, Feedback: "Clear steps.",
		},
		{
			ID: "sub-2", AssignmentID: assignmentID, StudentName: "Bella Student",
			SubmittedAt: time.Now().Add(-1 * time.Hour), SubmissionText: "Attached notes.",
			Status: "SUBMITTED", MaxMarks: 20,
		},
	}
}

func mockTeacherDashboard() domain.TeacherDashboard {
	first := domain.TeacherScheduleSlot{
		SlotID: "slot-1", DayOfWeek: "MONDAY", PeriodID: "per-1", PeriodName: "Period 1",
		PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45",
		ClassID: "cls-10", ClassName: "Grade 10", SectionID: "sec-a", SectionName: "A",
		SubjectID: "sub-math", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា", RoomNumber: "101",
	}
	second := domain.TeacherScheduleSlot{
		SlotID: "slot-2", DayOfWeek: "MONDAY", PeriodID: "per-2", PeriodName: "Period 2",
		PeriodNumber: 2, StartTime: "09:00", EndTime: "09:45",
		ClassID: "cls-11", ClassName: "Grade 11", SectionID: "sec-b", SectionName: "B",
		SubjectID: "sub-math", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា", RoomNumber: "202",
	}
	return domain.TeacherDashboard{
		TeacherName:          "Sarah Jenkins",
		Date:                 "2026-12-14",
		DayOfWeek:            "MONDAY",
		TodayPeriods:         []domain.TeacherScheduleSlot{first, second},
		CurrentPeriod:        &first,
		NextPeriod:           &second,
		TotalTodayClasses:    2,
		PendingUngradedCount: 3,
	}
}

func mockTeacherScope() domain.TeacherScopeView {
	return domain.TeacherScopeView{
		Classes: []domain.TeacherScopeClass{
			{
				ClassID: "cls-10", ClassName: "Grade 10", SectionID: "sec-a", SectionName: "A",
				IsHeadTeacher: true, CanTakeDaily: true, CanTakePeriod: true,
				Subjects: []domain.TeacherScopeSubject{
					{SubjectID: "sub-math", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
				},
			},
			{
				ClassID: "cls-11", ClassName: "Grade 11", SectionID: "sec-b", SectionName: "B",
				IsHeadTeacher: false, CanTakeDaily: false, CanTakePeriod: true,
				Subjects: []domain.TeacherScopeSubject{
					{SubjectID: "sub-math", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
					{SubjectID: "sub-phys", Name: "Physics"},
				},
			},
		},
	}
}

func mockTeacherSchedule() domain.TeacherSchedule {
	return domain.TeacherSchedule{
		TotalPeriods: 2,
		Slots: []domain.TimetableSlot{
			{
				ID: "slot-1", ClassID: "cls-10", ClassName: "Grade 10", SectionID: "sec-a", SectionName: "A",
				SubjectID: "sub-math", SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា",
				PeriodID: "per-1", PeriodName: "Period 1", PeriodNumber: 1,
				StartTime: "08:00", EndTime: "08:45", DayOfWeek: "MONDAY", RoomNumber: "101",
			},
			{
				ID: "slot-2", ClassID: "cls-11", ClassName: "Grade 11", SectionID: "sec-b", SectionName: "B",
				SubjectID: "sub-phys", SubjectName: "Physics",
				PeriodID: "per-2", PeriodName: "Period 2", PeriodNumber: 2,
				StartTime: "09:00", EndTime: "09:45", DayOfWeek: "TUESDAY", RoomNumber: "202",
			},
		},
	}
}

// mockAttendanceRoster is a register of the teacher grid, with a long Khmer name for the 390 px check.
func mockAttendanceRoster(classID string, sectionID string) domain.AttendanceRoster {
	today := time.Now().Format("2006-01-02")
	return domain.AttendanceRoster{
		ClassID: classID, SectionID: sectionID, Date: today, Mode: "DAILY",
		MinDate: time.Now().AddDate(0, 0, -7).Format("2006-01-02"), MaxDate: today,
		Students: []domain.AttendanceRosterStudent{
			{StudentID: "stu-1", DisplayName: "Alex Morgan", RollNumber: "01", Status: "PRESENT"},
			{StudentID: "stu-2", DisplayName: "សុខ ចាន់ដារ៉ាវិសាលសុវណ្ណារិទ្ធិ", RollNumber: "02", Status: "ABSENT"},
			{StudentID: "stu-3", DisplayName: "Bella Rodriguez-Montgomery", RollNumber: "03", Status: "LATE"},
		},
	}
}
