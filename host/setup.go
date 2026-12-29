package host

import (
	_ "embed"
	"fmt"
	"log"
	"net/http"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/mails"
)

// Mail is the platform's SMTP account, shared by every site.
type Mail struct {
	Host     string
	Port     int
	Username string
	Password string
	// From is the sender address, on a domain the SMTP account may send for.
	From string
}

// passwordPath is where emailed password links land. Gather has no page for
// this, and PocketBase's own is part of the dashboard, which isn't served.
const passwordPath = "/set-password"

var dbxAdmin = dbx.HashExp{"role": "admin"}

//go:embed password.html
var passwordPage []byte

const resetBody = `<p>Hello,</p>
<p>Choose a password for your account on {APP_NAME}.</p>
<p><a class="btn" href="{APP_URL}` + passwordPath + `#{TOKEN}" target="_blank" rel="noopener">Choose a password</a></p>
<p>Or paste this address into your browser:<br>{APP_URL}` + passwordPath + `#{TOKEN}</p>
<p>The link expires soon. If it has, the same page can send you a new one.</p>`

// disableSuperusers refuses superuser logins: a superuser can repoint mail and
// storage, edit the schema and take backups, none of which a site owner may do.
func disableSuperusers(app core.App) {
	app.OnRecordAuthRequest(core.CollectionNameSuperusers).BindFunc(func(e *core.RecordAuthRequestEvent) error {
		return e.ForbiddenError("Superuser login is disabled.", nil)
	})
	app.OnRecordRequestPasswordResetRequest(core.CollectionNameSuperusers).BindFunc(func(e *core.RecordRequestPasswordResetRequestEvent) error {
		return e.ForbiddenError("Superuser login is disabled.", nil)
	})
}

// configureMail points the site at the platform's SMTP account.
func configureMail(app core.App, name, baseURL string, m Mail) error {
	settings := app.Settings()
	settings.SMTP.Enabled = true
	settings.SMTP.Host = m.Host
	settings.SMTP.Port = m.Port
	settings.SMTP.Username = m.Username
	settings.SMTP.Password = m.Password
	settings.Meta.SenderAddress = m.From
	settings.Meta.AppURL = baseURL
	// Replace PocketBase's placeholders, but keep names chosen since.
	if settings.Meta.AppName == "Acme" {
		settings.Meta.AppName = name
	}
	if settings.Meta.SenderName == "Support" {
		settings.Meta.SenderName = name
	}
	if err := app.Save(settings); err != nil {
		return fmt.Errorf("save mail settings: %w", err)
	}

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return err
	}
	if users.ResetPasswordTemplate.Body == resetBody {
		return nil
	}
	users.ResetPasswordTemplate = core.EmailTemplate{Subject: "Choose your {APP_NAME} password", Body: resetBody}
	return app.Save(users)
}

// inviteAdmin creates the site's first admin and emails them a password link.
// It does nothing once the site has an admin.
func inviteAdmin(app core.App, email string) error {
	admin, err := createAdmin(app, email)
	if err != nil || admin == nil {
		return err
	}
	// The account exists either way, and the password page can resend.
	if err := mails.SendRecordPasswordReset(app, admin); err != nil {
		log.Printf("%s: invite to %s failed: %v", app.DataDir(), email, err)
	}
	return nil
}

// createAdmin makes email the site's first admin. It returns nil when the site
// already has one, or someone already holds that address.
func createAdmin(app core.App, email string) (*core.Record, error) {
	admins, err := app.CountRecords("users", dbxAdmin)
	if err != nil || admins > 0 {
		return nil, err
	}
	// Someone who signed up with this address hasn't proved it is theirs.
	if _, err := app.FindAuthRecordByEmail("users", email); err == nil {
		log.Printf("%s: %s already has an account; not making it an admin", app.DataDir(), email)
		return nil, nil
	}
	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return nil, err
	}
	admin := core.NewRecord(users)
	admin.SetEmail(email)
	admin.Set("role", "admin")
	admin.SetRandomPassword()
	if err := app.Save(admin); err != nil {
		return nil, fmt.Errorf("create admin: %w", err)
	}
	return admin, nil
}

func servePasswordPage(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(passwordPage)
}
