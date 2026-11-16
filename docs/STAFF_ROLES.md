# Staff and roles

Both sides use one access table each (`backend/apps/accounts/roles.py`). It is checked on every request
(platform requests at sign-in, ISP requests where the workspace is resolved), and `/me` returns it so the
menu shows only what the role covers. A page outside your role says so instead of showing errors.

## Syltech (platform console)

| Role | Sees | Changes |
|---|---|---|
| Super admin | Everything | Everything, including Staff |
| Network admin | Overview, Network, ISPs | Network |
| Tech | Overview, Network, ISPs, SMS providers, payment and security settings | Those integrations |
| Customer support | Overview, Network, ISPs, Site content, Billing and Tariff (to look things up) | ISPs, Site content |
| Finance | Overview, ISPs, Billing, Tariff and plans, SMS and Team pricing, Syltech payment account | Billing, Tariff, prices |

Anything not in the table is for super admins only, so a new platform page is safe by default.
Platform → Staff: invite with a role (a one-time link, valid 3 days), change roles (they're signed out and
come back with the new menu), remove access, new link or password reset. There is always at least one
active super admin. Platform and ISP accounts are separate (different emails).

## ISPs (the paid "Team" add-on)

| Role | Sees |
|---|---|
| Owner | Everything, and is never billed for |
| Admin | Everything day to day, Team (not other admins) |
| Customer support | Customers, tickets, vouchers, payments (view), customer analytics, SMS |
| Finance | Payments, payment settings (view), billing, money analytics, vouchers (view) |
| Technician | Routers, packages (view), customers (view), service availability, tickets |

- Switching Team (or SMS) on shows the rate and needs a yes; the server refuses without it and records the
  accepted rate. Team is billed per active staff member (not the owner) per month on the Syltech invoice;
  finance sets the rate in Platform → Tariff → Paid add-ons.
- Switching Team off removes staff access and stops the charge.
- For now one email works for one ISP (the dashboard has no workspace switcher yet).

## Tours

Each person's tour offers only the sections their role covers; the platform console has its own tour.
