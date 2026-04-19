# Deploy On Render (Cron Job)

## 1) Push this repo to GitHub
Render will deploy from your GitHub repository.

## 2) Create service from Blueprint
In Render dashboard, choose `New +` -> `Blueprint` and select this repo.
Render will read `render.yaml`.

## 3) Set environment values
Set these in Render (or confirm defaults from `render.yaml`):
- `EMAIL_FROM`
- `EMAIL_APP_PASSWORD`
- `GITHUB_URL`
- `LINKEDIN_URL`
- `SMTP_HOST`
- `SMTP_PORT`
- `MAX_WORKERS`
- `DRY_RUN`
- `CONTACTS_FILE`
- `RESUME_PATH`
- `RESUME_NAME`
- `SENT_LOG_FILE`

## 4) First run safety
Keep `DRY_RUN=true` for first schedule run.
After logs look correct, change to `DRY_RUN=false`.

## 5) Important note about duplicate prevention on Render
This app uses `SENT_LOG_FILE` to remember sent emails.
On Render cron jobs, local filesystem is generally ephemeral between runs.
That means sent history may reset, and old recipients can be emailed again.

For strict no-resend across runs, store sent recipients in an external DB (Render Postgres/Redis).

## 6) Contacts and resume files
`CONTACTS_FILE` and `RESUME_PATH` should point to files committed in your repo,
for example `contacts.txt` and `shreyas_96.pdf`.
