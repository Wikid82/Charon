# Pinglet Notification Provider: Manual Test Checklist

This is the live smoke test that must pass before the Pinglet provider merges. Hermes has only been tested against fakes, so the points marked **Record** are unconfirmed Pinglet behaviour. Write down what you see in each; the results go in `docs/reports/qa_report.md`.

## Before you start

- Use a throwaway Pinglet namespace and topic, and a test API key you will revoke afterwards.
- Run the PR image of Charon (or a build of the `feat/pinglet` branch) and sign in as an admin.
- Have the Pinglet app (or whichever device receives the topic) open so you can see notifications arrive.
- Never paste the API key into an issue, a commit or a chat.

## Optional: automated live check

This exercises Charon's own settings mapping against the real service. The key is read from your shell environment and is never printed.

```bash
cd backend
PINGLET_LIVE_KEY=... PINGLET_LIVE_NAMESPACE=... PINGLET_LIVE_TOPIC=... \
  go test -tags pinglet_live ./internal/services/ -run TestPingletLive -v
```

## Checklist

1. **Minimal payload.** Add a Pinglet provider (Settings, Notifications, Add Provider), choose the Minimal template, and press **Send Test Notification**. The message should arrive. **Record** whether Charon reports success and what status code Pinglet returns.
2. **Detailed payload on a free account.** Switch to the Detailed template and send a test. **Record** whether Pinglet accepts it, ignores the extra `data`, or rejects it. The form already warns that Detailed may need a Pro account.
3. **Unknown fields.** Use a custom template that adds an extra `"time"` key next to `message`. **Record** whether Pinglet accepts or rejects it. If it rejects it, the custom-template check needs a list of allowed keys.
4. **Priority and level.** Under Advanced, try each priority and each level. Confirm they show up correctly on the device.
5. **Bad key.** Enter a wrong API key and send a test. Expect "Provider rejected authentication".
6. **Wrong namespace.** Use a namespace your key does not belong to. **Record** the message Charon shows.
7. **Rate limiting.** Send about 20 tests in quick succession. **Record** whether Pinglet answers with a rate-limit status and whether it says how long to wait.
8. **Security event.** Tick a security event box on the provider and trigger one (for example a request your WAF blocks). Confirm it reaches the device.
9. **No key in logs.** Look through Charon's container logs. They must contain neither `pinglet_` nor `Bearer`.
10. **Backup and restore.** Create a backup with a Pinglet provider, restore it, then send a test. The saved key must still work.
11. **Kill switch.** As an admin, call the settings API to set `feature.notifications.service.pinglet.enabled` to `false` and confirm sends stop. Set it back to `true` and confirm they resume. There is no toggle in the UI for this.
12. **Key re-entry.** Edit the provider and change the Custom server URL. The form must ask for the API key again.
13. **Custom server URL.** An `http://` address must be refused inline. An `https://` address is accepted.

## After the test

- Revoke the test key.
- Record each result, especially every **Record** item, in the QA report.
- If a result needs a code change (for example unknown fields or rate limits), it lands as a further `fix(notifications)` commit in the same PR.
