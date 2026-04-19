package main

import (
	"bufio"
	"encoding/base64"
	"encoding/csv"
	"errors"
	"fmt"
	"log"
	"net/smtp"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/joho/godotenv"
)

// Contact represents a single recipient and the role they are hiring for
type Contact struct {
	Name  string
	Email string
	Role  string
}

type Config struct {
	FromEmail    string
	Password     string
	SMTPHost     string
	SMTPPort     string
	MaxWorkers   int
	DryRun       bool
	ContactsFile string
	GitHubURL    string
	LinkedInURL  string
	ResumePath   string
	ResumeName   string
	SentLogFile  string
}

func main() {
	_ = godotenv.Load()

	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	// 1. Read Contacts from File
	contacts, err := loadContacts(cfg.ContactsFile)
	if err != nil {
		log.Fatalf("Failed to load contacts: %v", err)
	}

	sentEmails, err := loadSentEmails(cfg.SentLogFile)
	if err != nil {
		log.Fatalf("Failed to read sent log: %v", err)
	}

	contacts, skippedAlreadySent, skippedDuplicate := filterPendingContacts(contacts, sentEmails)
	if len(contacts) == 0 {
		log.Printf("No pending contacts. Skipped already sent: %d | Duplicates in file: %d", skippedAlreadySent, skippedDuplicate)
		return
	}

	// 2. Setup SMTP Authentication
	auth := smtp.PlainAuth("", cfg.FromEmail, cfg.Password, cfg.SMTPHost)

	// 3. Send Emails with controlled concurrency
	var wg sync.WaitGroup
	sema := make(chan struct{}, cfg.MaxWorkers)
	var mu sync.Mutex
	var successCount, failCount int
	sentThisRun := make(map[string]struct{})

	fmt.Printf("Starting email automation for %d contacts with %d workers (dry-run=%t). Skipped already sent: %d | Duplicates in file: %d\n", len(contacts), cfg.MaxWorkers, cfg.DryRun, skippedAlreadySent, skippedDuplicate)

	for _, contact := range contacts {
		wg.Add(1)

		// Launch a Goroutine for each email, bounded by worker capacity.
		go func(c Contact) {
			defer wg.Done()
			sema <- struct{}{}
			defer func() { <-sema }()

			err := sendEmail(c, cfg, auth)
			mu.Lock()
			if err != nil {
				failCount++
			} else {
				successCount++
				sentThisRun[normalizeEmail(c.Email)] = struct{}{}
			}
			mu.Unlock()
		}(contact)
	}

	// Wait for all Goroutines to finish
	wg.Wait()

	if !cfg.DryRun && len(sentThisRun) > 0 {
		emails := make([]string, 0, len(sentThisRun))
		for email := range sentThisRun {
			emails = append(emails, email)
		}
		if err := appendSentEmails(cfg.SentLogFile, emails); err != nil {
			log.Printf("Warning: could not update sent log (%s): %v", cfg.SentLogFile, err)
		}
	}

	fmt.Printf("Done. Success: %d | Failed: %d\n", successCount, failCount)
}

func loadConfig() (Config, error) {
	cfg := Config{
		FromEmail:    strings.TrimSpace(os.Getenv("EMAIL_FROM")),
		Password:     strings.TrimSpace(os.Getenv("EMAIL_APP_PASSWORD")),
		SMTPHost:     strings.TrimSpace(getEnv("SMTP_HOST", "smtp.gmail.com")),
		SMTPPort:     strings.TrimSpace(getEnv("SMTP_PORT", "587")),
		MaxWorkers:   getEnvInt("MAX_WORKERS", 3),
		DryRun:       getEnvBool("DRY_RUN", false),
		ContactsFile: strings.TrimSpace(getEnv("CONTACTS_FILE", "contacts.txt")),
		GitHubURL:    strings.TrimSpace(getEnv("GITHUB_URL", "")),
		LinkedInURL:  strings.TrimSpace(getEnv("LINKEDIN_URL", "")),
		ResumePath:   strings.TrimSpace(getEnv("RESUME_PATH", "")),
		ResumeName:   strings.TrimSpace(getEnv("RESUME_NAME", "")),
		SentLogFile:  strings.TrimSpace(getEnv("SENT_LOG_FILE", "sent_recipients.txt")),
	}

	if cfg.FromEmail == "" {
		return Config{}, errors.New("EMAIL_FROM is required")
	}
	if cfg.Password == "" && !cfg.DryRun {
		return Config{}, errors.New("EMAIL_APP_PASSWORD is required unless DRY_RUN=true")
	}
	if cfg.MaxWorkers < 1 {
		cfg.MaxWorkers = 1
	}
	if cfg.ContactsFile == "" {
		cfg.ContactsFile = "contacts.txt"
	}
	if cfg.ResumeName == "" {
		cfg.ResumeName = filepath.Base(cfg.ResumePath)
	}
	if !cfg.DryRun && cfg.ResumePath != "" {
		if _, err := os.Stat(cfg.ResumePath); err != nil {
			return Config{}, fmt.Errorf("RESUME_PATH is invalid: %w", err)
		}
	}
	if cfg.SentLogFile == "" {
		cfg.SentLogFile = "sent_recipients.txt"
	}

	return cfg, nil
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func loadSentEmails(path string) (map[string]struct{}, error) {
	result := make(map[string]struct{})
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return result, nil
		}
		return nil, err
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		email := normalizeEmail(scanner.Text())
		if email == "" {
			continue
		}
		result[email] = struct{}{}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return result, nil
}

func filterPendingContacts(contacts []Contact, alreadySent map[string]struct{}) ([]Contact, int, int) {
	pending := make([]Contact, 0, len(contacts))
	seenThisBatch := make(map[string]struct{})
	var skippedAlreadySent, skippedDuplicate int

	for _, contact := range contacts {
		email := normalizeEmail(contact.Email)
		if email == "" {
			skippedDuplicate++
			continue
		}
		if _, exists := alreadySent[email]; exists {
			skippedAlreadySent++
			continue
		}
		if _, exists := seenThisBatch[email]; exists {
			skippedDuplicate++
			continue
		}

		seenThisBatch[email] = struct{}{}
		pending = append(pending, contact)
	}

	return pending, skippedAlreadySent, skippedDuplicate
}

func appendSentEmails(path string, emails []string) error {
	if len(emails) == 0 {
		return nil
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()

	for _, email := range emails {
		if _, err := file.WriteString(normalizeEmail(email) + "\n"); err != nil {
			return err
		}
	}

	return nil
}

func getEnv(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func getEnvInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func getEnvBool(key string, fallback bool) bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if raw == "" {
		return fallback
	}
	return raw == "1" || raw == "true" || raw == "yes"
}

// loadContacts parses the txt file into a slice of Contact structs
func loadContacts(filename string) ([]Contact, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var rows []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rows = append(rows, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	reader := csv.NewReader(strings.NewReader(strings.Join(rows, "\n")))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	records, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}

	contacts := make([]Contact, 0, len(records))
	for _, record := range records {
		if len(record) != 3 {
			log.Printf("Skipping invalid line (needs 3 fields: Name,Email,Role): %v", record)
			continue
		}

		name := strings.TrimSpace(record[0])
		email := strings.TrimSpace(record[1])
		role := strings.TrimSpace(record[2])
		if name == "" || email == "" || role == "" {
			log.Printf("Skipping invalid contact with empty value: %v", record)
			continue
		}

		contacts = append(contacts, Contact{Name: name, Email: email, Role: role})
	}

	return contacts, nil
}

// getTemplate returns the correct Subject and Body based on the Role
func getTemplate(c Contact, cfg Config) (string, string) {
	var subject, body string
	linksBlock := fmt.Sprintf("LinkedIn: %s\nGitHub: %s", cfg.LinkedInURL, cfg.GitHubURL)

	switch strings.ToLower(c.Role) {
	case "backend":
		subject = "Software Engineering Intern - IIIT CSE Student - Go & Distributed Systems"
		body = fmt.Sprintf("Hi %s,\n\nI'm a 2nd-year CSE student at IIIT Bhagalpur actively looking for a Summer 2026 SDE internship. I've been following your engineering blog and would love to contribute to your backend team.\n\nRecently, I built a fault-tolerant decentralized file storage system using Go. I designed the architecture to handle automated chunking and reconstruction across 5+ nodes, leveraging goroutines for concurrent uploads and optimizing network throughput by 40%%.\n\nI am highly comfortable with RESTful APIs, concurrent processing, and system design. I've attached my resume and included my profile links below.\n\nAre you currently taking on summer interns for the backend team?\n\nBest regards,\nShreyas Prajapati\n%s", c.Name, linksBlock)

	case "flutter":
		subject = "Flutter Developer Intern - B.Tech CSE - Shreyas Prajapati"
		body = fmt.Sprintf("Hi %s,\n\nI'm a 2nd-year CSE student at IIIT Bhagalpur reaching out to see if you are hiring mobile development interns for Summer 2026.\n\nI specialize in building performant, offline-first applications with Flutter and Dart. Recently, I developed and shipped 'Looped', a habit tracker utilizing a Hive NoSQL database to persist 1,000+ local entries, complete with a custom event scheduling framework. I also have experience interfacing mobile UIs with ML models and cross-origin REST endpoints.\n\nI've attached my resume and included my profile links below so you can check out my code quality. Let me know if you have a few minutes to chat next week!\n\nBest,\nShreyas Prajapati\n%s", c.Name, linksBlock)

	default:
		// Fallback generic template just in case
		subject = "Software Engineering Intern - Summer 2026"
		body = fmt.Sprintf("Hi %s,\n\nI am a 2nd-year CSE student at IIIT Bhagalpur looking for a Software Engineering Internship for Summer 2026. I have strong experience in backend development, mobile apps, and C++. I have attached my resume and included my profile links below. I would love to connect and discuss potential opportunities.\n\nBest,\nShreyas Prajapati\n%s", c.Name, linksBlock)
	}

	return subject, body
}

// sendEmail formats and dispatches the email via SMTP
func sendEmail(contact Contact, cfg Config, auth smtp.Auth) error {
	subject, body := getTemplate(contact, cfg)
	address := cfg.SMTPHost + ":" + cfg.SMTPPort

	if cfg.DryRun {
		fmt.Printf("[DRY-RUN] Would send %s template to %s\n", contact.Role, contact.Email)
		return nil
	}

	msg, err := buildEmailMessage(contact.Email, cfg.FromEmail, subject, body, cfg.ResumePath, cfg.ResumeName)
	if err != nil {
		log.Printf("[FAILED] Could not build email for %s: %v", contact.Email, err)
		return err
	}

	err = smtp.SendMail(address, auth, cfg.FromEmail, []string{contact.Email}, msg)
	if err != nil {
		log.Printf("[FAILED] Could not send to %s (%s): %v", contact.Email, contact.Role, err)
		return err
	}
	fmt.Printf("[SUCCESS] Sent %s template to %s\n", contact.Role, contact.Email)
	return nil
}

func buildEmailMessage(to, from, subject, body, resumePath, resumeName string) ([]byte, error) {
	if strings.TrimSpace(resumePath) == "" {
		headers := []string{
			fmt.Sprintf("From: %s", from),
			fmt.Sprintf("To: %s", to),
			fmt.Sprintf("Subject: %s", subject),
			"MIME-Version: 1.0",
			"Content-Type: text/plain; charset=UTF-8",
		}
		return []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + body), nil
	}

	fileBytes, err := os.ReadFile(resumePath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(resumeName) == "" {
		resumeName = filepath.Base(resumePath)
	}

	boundary := "BOUNDARY-EMAIL-AUTOMATOR-2026"
	headers := []string{
		fmt.Sprintf("From: %s", from),
		fmt.Sprintf("To: %s", to),
		fmt.Sprintf("Subject: %s", subject),
		"MIME-Version: 1.0",
		fmt.Sprintf("Content-Type: multipart/mixed; boundary=%s", boundary),
	}

	encoded := base64.StdEncoding.EncodeToString(fileBytes)
	wrapped := wrapBase64(encoded, 76)

	var b strings.Builder
	b.WriteString(strings.Join(headers, "\r\n"))
	b.WriteString("\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n\r\n")
	b.WriteString(body + "\r\n\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: application/pdf\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString(fmt.Sprintf("Content-Disposition: attachment; filename=\"%s\"\r\n\r\n", resumeName))
	b.WriteString(wrapped)
	b.WriteString("\r\n--" + boundary + "--\r\n")

	return []byte(b.String()), nil
}

func wrapBase64(s string, lineLen int) string {
	if lineLen <= 0 || len(s) <= lineLen {
		return s
	}

	var out strings.Builder
	for i := 0; i < len(s); i += lineLen {
		end := i + lineLen
		if end > len(s) {
			end = len(s)
		}
		out.WriteString(s[i:end])
		out.WriteString("\r\n")
	}
	return strings.TrimRight(out.String(), "\r\n")
}
