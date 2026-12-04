---
name: callified-dashboard-ui
description: Implement or review Callified dashboard UI changes in the React SPA, especially CRM, campaigns, calls, reporting, and Superadmin. Use for dashboard screenshots and workflow checks, not the marketing website.
---

# Callified Dashboard UI

1. Start at the route in `frontend/src/App.jsx` and the closest existing page. Check `frontend/src/index.css` and `frontend/src/contexts/ThemeContext.jsx` before adding styles. Reuse shared `AppIcon`, `AppSelect`, Ant Design theming, and existing brand assets where appropriate.
2. Optimize for the operator's next action. Keep CRM and report rows scannable and their filters and actions reachable. Distinguish unique leads from call attempts and confirmed live states from stale or loading data. For sensitive Superadmin actions, show the target organization or account and the consequence before confirmation.
3. Verify the API contract and relevant loading, empty, error, disabled, and success states. Never present unknown counts as zero or unconfirmed activity as live. Check realistic long labels, keyboard access, dialog dismissal, and consistent control backgrounds in light and dark themes.
4. Run `npm run build` from `frontend/`. Exercise the changed workflow with Playwright at desktop and narrow mobile widths. Use the closest test in `tests/ui_e2e/` or a focused local preview with synthetic data. Check both themes when changing shared styles. Do not use real contacts, credentials, or calls for preview fixtures.
5. When asked for screenshots, capture the implemented view after it settles with the relevant menu, dialog, or filter visible. Keep passwords blank, label mocked data, and distinguish browser verification from live integration testing.
