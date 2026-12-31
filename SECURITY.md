# Security Policy

## Reporting a Vulnerability

If you discover a security vulnerability in **LensaData** (such as authentication bypass, RBAC escalation, credential encryption flaws, SQL injection, or PII redaction issues), please report it responsibly instead of opening a public issue.

- **Contact:** `siddiqqulhakim@gmail.com`
- **What to include:**
  - A clear description of the vulnerability and potential impact
  - Steps to reproduce or proof-of-concept details
  - Affected component (`api`, `frontend`, `worker`, or `deploy`)

## Security Architecture Highlights

- Domain-scoped **default-deny RBAC**
- Encrypted connector credentials (**AES-256-GCM**)
- Layered PII/sensitive column redaction on sample data and query previews
- Automated CI security scans via `.github/workflows/security.yml`
