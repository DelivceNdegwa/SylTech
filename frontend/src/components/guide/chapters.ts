import type { Mood } from "./mascot";

/**
 * The guided tour, in the order an ISP sets things up: routers, speeds and packages, customers,
 * getting paid, then the tools for keeping customers happy.
 *
 * A step points at an element marked `data-tour="<target>"` (the first visible match of the list wins,
 * so desktop and phone can point at different things). `click` steps wait for the person to press the
 * highlighted control themselves; the tour never saves or submits anything.
 */
export type Step = {
  route?: string;
  target?: string | string[];
  title: string;
  body: string;
  tip?: string;
  mood?: Mood;
  click?: string; // what to tell them to press, e.g. "Tap “Add a router”"
  desktopOnly?: boolean;
  list?: string[];
  /** Wording for a particular role, e.g. a super admin isn't told to "ask a super admin". An empty tip removes it. */
  as?: Record<string, Partial<Pick<Step, "title" | "body" | "tip">>>;
};

export type ChapterId = "start" | "routers" | "packages" | "customers" | "payments" | "vouchers" | "analytics" | "tickets" | "sms" | "settings"
  | "p_start" | "p_inbox" | "p_network" | "p_isps" | "p_money" | "p_integrations" | "p_content" | "p_staff" | "p_activity" | "p_health";

/** `section`: shown only to roles whose access table includes it (none: everyone). */
export type Chapter = { id: ChapterId; title: string; blurb: string; minutes: number; steps: Step[]; section?: string | string[] };

export const CHAPTERS: Chapter[] = [
  {
    id: "start", title: "Find your way around", blurb: "The menu, alerts, and the order to set things up.", minutes: 1,
    steps: [
      { route: "/overview", target: ["nav", "menu"], mood: "point", title: "Everything starts from this menu",
        body: "Day-to-day work is at the top: routers, packages, subscribers and payments. Analytics and tickets are below them, and Settings sits at the bottom." },
      { route: "/overview", target: ["network", "setup"], mood: "point", title: "Your network at a glance",
        body: "Each router appears here. Green means online. If one goes down, it jumps to the top of this page with how many customers it affects.",
        tip: "Not showing up when customers search for internet near them? A box here lists exactly what's missing, like payments or a router's location." },
      { route: "/overview", target: "bell", mood: "point", title: "Alerts land in the bell",
        body: "A router going down or coming back, a broadcast that finished sending. Critical outages can also send you an SMS." },
      { route: "/overview", target: "theme", mood: "wave", title: "Pick a look that suits you",
        body: "Dusk is the default. Linen is a soft light theme for bright offices, and there are plain Light and Dark too.",
        tip: "Your choice is remembered on this device." },
      { route: "/overview", target: "slim", desktopOnly: true, mood: "point", title: "Need more room?",
        body: "Collapse the menu to icons. Hover an icon to see its name." },
      { route: "/overview", mood: "think", title: "The order that works",
        body: "Set things up in this order and nothing will be missing when you need it:",
        list: ["Connect a router", "Make your speeds (e.g. 5 Mbps)", "Make packages from them (speed + price + time)", "Add customers, or let hotspot customers buy", "Connect M-Pesa so payments switch packages on"],
        tip: "If you start something out of order, Syltech offers to create what's missing and brings you back." },
      { route: "/overview", target: ["expiring-today", "setup"], mood: "point", title: "PPPoE packages ending today",
        body: "Home (PPPoE) customers whose package ends today, earlier or later today, soonest first. Tap one to renew them, or “See all” for the full list (Subscribers → PPPoE expiring today)." },
      { route: "/overview", target: ["setup-chip", "header"], mood: "cheer", title: "Your setup steps",
        body: "Until you're live, “Setup” at the top shows how many steps are done and how many are left: business, router, payments, packages, go live. Press it to see the step you're on and jump straight to it.",
        tip: "It also opens by itself when you sign in, and cheers each step you finish. Syltech may have done some steps for you already." },
    ],
  },
  {
    id: "routers", section: "routers", title: "Connect a router", blurb: "Add a MikroTik and get it online.", minutes: 1,
    steps: [
      { route: "/routers", target: "actions", mood: "point", click: "Tap “Add a router”", title: "Start with your router",
        body: "Everything else (packages, customers, payments) runs through your routers, so this comes first." },
      { route: "/routers/new", target: ["router-name", "router-form"], mood: "point", title: "Name it like your team does",
        body: "For example “Kahawa West tower”." },
      { route: "/routers/new", target: ["router-location", "router-form"], mood: "point", title: "Where is it?",
        body: "Standing next to it? Tap “Use my location”. Otherwise search the area (“Gachororo”, a landmark) or tap the map. Syltech fills in the county and ward, and nearby customers find you on its map.",
        tip: "It's optional now. You can set or move it later on the router's page." },
      { route: "/routers/new", target: ["router-mode", "router-form"], mood: "point", title: "Who will it serve?",
        body: "Hotspot customers buy time on shared Wi-Fi. PPPoE customers are homes and businesses with their own login. One router can do both." },
      { route: "/routers/new", target: ["router-save", "router-form"], mood: "think", title: "Then paste one script",
        body: "After saving, you get one script to paste into WinBox → New Terminal. It works on RouterOS 6 and 7, and that's all you paste: once the router connects, Syltech sets up your hotspot Wi-Fi itself (named after your business) when the router's Wi-Fi is free. If Syltech ever moves to a new address, it points the hotspot's sign-in page there by itself; there's nothing to paste again.",
        tip: "You can leave this form now. Nothing is saved until you press the button." },
      { route: "/routers", target: ["fleet", "header"], mood: "point", title: "Watch them here",
        body: "Each router shows whether it's online, how busy it is and how many customers it has. Open one to see its reliability, or to move its pin and set how far it reaches.",
        tip: "Not using a router any more? Press “Not in use” on its page (it doesn't turn the router off). Alerts stop, it leaves your map, and its history is kept." },
      { route: "/routers", target: ["routers-map", "fleet"], mood: "wave", title: "Your network on the map",
        body: "Your routers and pinned customers by county, then ward, then the exact spot. Pick an area to narrow the table; tap a router to open it." },
      { route: "/routers", target: ["fleet", "header"], mood: "think", title: "PPPoE is set up for you",
        body: "When a router that serves PPPoE comes online, Syltech adds what home customers need: an address pool, a PPPoE server on its LAN, and internet sharing. A router that already runs its own PPPoE server is used as it is. Open the router to see it under “PPPoE for home customers”, with Set up PPPoE if it was skipped." },
      { route: "/monitor", target: ["monitor-summary", "header"], mood: "point", title: "Live monitor",
        body: "Every account, online or not, read from your routers every minute: IP and MAC, how long they've been online, data used (download and upload), speed right now in each direction against their plan, and their package. Speed now is how fast they're using the internet at that moment, not how much they've used. Pick a router at the top, or All routers." },
      { route: "/monitor", target: ["monitor-kind", "header"], mood: "point", title: "Everyone, or one kind",
        body: "The monitor starts with everyone, home (PPPoE) and hotspot together, and each row says which kind it is. Choose PPPoE (home) or Hotspot to see only those." },
      { route: "/monitor", target: ["monitor-table", "header"], mood: "think", title: "Find the ones who need you",
        body: "Filter to Offline, Offline 3+ days (likely to leave), or Near their plan's limit (ready for a bigger package). Search, download a CSV, or turn auto-refresh off. Each row has details, a speed test, and Disconnect to clear a stuck session." },
      { route: "/speed-test", target: ["speed-target", "header"], mood: "point", title: "Speed test",
        body: "Test a customer, a package or a speed profile. The test runs on the device you're holding against Cloudflare's nearest server, like fast.com, so it matches what customers see. It shows the burst peak (the fast first seconds) against the package's burst, and the steady speed against the plan.",
        tip: "Syltech watches the login on the router during the test. If the router saw far less traffic than the device got, the device wasn't on that login, and the result says so instead of judging the package. For a package, Syltech makes a 30-minute test login to sign in with." },
      { route: "/speed-test", target: ["speed-dial", "speed-target"], mood: "point", title: "Watch it run",
        body: "While the test runs, the dial fills to the speed right now and the amber mark is the plan, first for download, then upload. Below it you see the delay, download and upload as each finishes. The full result, with a bar for every second, stays in Recent tests. If the device isn't on your network (another Wi-Fi, a cable or mobile data), Syltech says so before the test, because it would measure that connection, not your package." },
    ],
  },
  {
    id: "packages", section: "packages", title: "Speeds and packages", blurb: "What you sell and for how much.", minutes: 1,
    steps: [
      { route: "/packages", target: "tab-speeds", mood: "point", title: "First, speeds",
        body: "A speed is just a limit, like 5 Mbps down and 2 Mbps up. Make a few once and reuse them in many packages." },
      { route: "/packages", target: "actions", mood: "point", title: "Then packages",
        body: "A package is a speed, a price and how long it lasts. Hotspot packages are for Wi-Fi buyers: set how many devices can be online at once (one by default, empty for any number). A phone that signed in once is let back in by itself for 30 days, even after Wi-Fi was off. PPPoE packages are monthly plans for homes and businesses.",
        tip: "No speed yet? The package form lets you make one on the spot and carries on where you left off." },
      { route: "/packages", target: ["sync", "header"], mood: "think", title: "Syltech puts them on your routers",
        body: "Each package becomes a profile on your routers by itself. If a router is offline, it catches up when it's back, and this strip shows it." },
      { route: "/packages", target: ["package-actions", "package-list"], mood: "point", title: "Change or remove a package",
        body: "The pencil on a package opens it to change its price, speed, time or routers; your routers are updated by themselves. The bin deletes it. A package customers are still using can't be deleted: pause it (On sale) to stop new sales, and delete it once they've expired." },
      { route: "/packages", target: ["package-list", "tab-hotspot"], mood: "wave", title: "Tip: what sells",
        body: "Short, cheap hotspot packages (an hour for KES 10–20) sell the most. A weekly package keeps regulars coming back without paying every day." },
    ],
  },
  {
    id: "customers", section: "subscribers", title: "Customers", blurb: "Add home customers and keep them renewing.", minutes: 1,
    steps: [
      { route: "/subscribers", target: "actions", mood: "point", title: "Add home customers here",
        body: "Give each customer a Name: it's their username on your router (no spaces). Their full name is optional. PPPoE customers also get a password, and no router to pick: their login goes on every PPPoE router, and Syltech notes which one they connect through. For hotspot customers the name is their password too, and you don't need their device's MAC address: the first time they sign in on your Wi-Fi with that name, Syltech links that device to them. Until then their customer account shows them how to connect. Hotspot customers who pay on your Wi-Fi page appear by themselves." },
      { route: "/subscribers/new", target: ["sub-name", "header"], mood: "point", title: "Name first, full name optional",
        body: "The Name is the login on your router, so it has no spaces (typing a space adds a dot). If another customer already has it, Syltech adds the next number (john1, john2), and the customer's page shows the name they got. Hotspot: no MAC needed; their first sign-in on the Wi-Fi fills it in, and you'll see it under Device afterwards." },
      { route: "/subscribers", target: ["header"], mood: "wave", title: "Customers have their own account",
        body: "At /account (“My account” on your Wi-Fi page, “Sign in to my internet” on the Syltech home page, and Sign in → Internet customer) customers have one dashboard for every provider they use. They sign in directly (finding a provider on the map is only for people who aren't customers yet) with their username and password, or their Wi-Fi username or code (and an SMS code, when Syltech has that switched on and you send SMS). They never pick a provider: Syltech finds you, and their dashboard lists every provider they use with whether the network is up and whether they have a package. A Light/Dark switch sits at the top of the Wi-Fi page and the account. They see their package and time left, whether their connection is healthy (with Call and Report buttons when it isn't, and for Wi-Fi customers a Connect this phone button that signs them in with one tap while they're on your Wi-Fi), who's online and data used, test their speed (against their package's burst and plan), buy or renew by M-Pesa, use vouchers you gave their phone number, see past packages with receipts, and report problems, which land in Tickets → Customers." },
      { route: "/subscribers", target: ["sub-list", "header"], mood: "point", title: "Hotspot customers have a login",
        body: "Each hotspot customer has a login: the name you gave them, or a short code when they bought on your Wi-Fi page. It's shown before their device in the list, and it's their username and their password, so they can use their package on another phone from the Login tab of your hotspot page. They also get it by SMS when they pay. Lost their code? The Reconnect tab finds their package from the M-Pesa receipt. Open a customer to see the code or give a new one. Under Details → Edit you can also change their name, full name, MAC and, for hotspot, router (Syltech moves their login from the old router to the new one)." },
      { route: "/subscribers", target: ["filters", "header"], mood: "point", title: "Know who's about to run out",
        body: "“Expiring” shows who runs out soon, and “PPPoE expiring today” who runs out today, so you can remind them before they leave. With SMS set up, Syltech reminds them for you." },
      { route: "/subscribers", target: ["sub-list", "header"], mood: "think", title: "Open a customer for everything else",
        body: "Extend or change their package, change exactly when their service ends (owners and admins), take a cash payment, see their M-Pesa history, or open a ticket. Under Location, pin where they live: the installer can do it at their door with “Use my location”. A second line for the same person? Use “Add another service”.",
        tip: "Customers who keep renewing are gold. Analytics → Customers shows how many come back to buy again." },
      { route: "/subscribers", target: ["download", "header"], mood: "point", title: "Take it with you",
        body: "Every table has a Download menu: Excel for working with the numbers, a PDF report to print or send, or CSV. It uses the filters you've chosen on screen." },
    ],
  },
  {
    id: "payments", section: "payments", title: "Getting paid", blurb: "M-Pesa in, packages on, automatically.", minutes: 1,
    steps: [
      { route: "/settings/payments", target: ["mpesa", "settings-tabs"], mood: "point", title: "Connect your M-Pesa",
        body: "Add your till or paybill here, and choose how hotspot customers pay: an M-Pesa prompt on their phone, paying your till or paybill from the M-Pesa menu, or both. Your keys are encrypted, and Syltech never shows them again.",
        tip: "Till or paybill only? You don't need the passkey. Customers see your number and the amount, pay, and are switched on the moment Safaricom confirms it." },
      { route: "/payments", target: ["pay-summary", "header"], mood: "point", title: "Every payment, as it happens",
        body: "When M-Pesa confirms a payment, the package switches on by itself. Nobody has to do anything." },
      { route: "/payments", target: ["pay-status", "header"], mood: "think", title: "When a payment fails",
        body: "Each failed payment shows why: cancelled, wrong PIN or not enough money. That answers most “I paid but…” calls in seconds.",
        tip: "Paid but not connected? Check here first, then issue a voucher so they're back online while you look into it." },
      { route: "/settings/payments", target: ["paybill", "mpesa"], mood: "point", title: "Till and paybill, no prompt needed",
        body: "Turn on till/paybill payments and customers pay from the M-Pesa menu. Home customers use their username as the account; hotspot customers get a short code to type (paybill) or pay from the number they gave (till). Press “Test” to see a payment arrive before customers use it.",
        tip: "Test payments are never credited to anyone. Sandbox: put the 600xxx shortcode from Daraja's C2B simulator in “Menu payments number” (174379 is for prompts only). If Safaricom is down, it still turns on and Syltech sends the pretend payment itself." },
      { route: "/payments", target: ["pay-status", "header"], mood: "think", title: "When the account number is wrong",
        body: "A paybill payment that matches nobody waits under “Needs a customer”. Pick the right customer once and it's applied: no money is lost." },
    ],
  },
  {
    id: "vouchers", section: "vouchers", title: "Vouchers", blurb: "Codes for shops, cash, and saying sorry.", minutes: 1,
    steps: [
      { route: "/vouchers", target: ["voucher-issue", "header"], mood: "point", click: "Tap “Issue one voucher”", title: "One code for one customer",
        body: "For someone who paid cash, whose M-Pesa payment didn't switch on, or as a thank-you." },
      { route: "/vouchers", target: ["issue-form", "header"], mood: "think", title: "Say why, so the books stay right",
        body: "Cash is recorded as money in. An M-Pesa problem or goodwill is recorded as KES 0, so your sales stay accurate.",
        tip: "Reward loyal customers: a free day as goodwill after many renewals keeps them with you." },
      { route: "/vouchers", target: ["voucher-make", "header"], mood: "wave", title: "Batches for shops",
        body: "Make 50 or 100 codes to print and sell through a shop. Name the batch after the shop to see who sold what.",
        tip: "Customer had an outage or a failed payment? A goodwill voucher says sorry better than words." },
    ],
  },
  {
    id: "analytics", section: ["availability", "customer_analytics", "payment_analytics"], title: "Analytics", blurb: "Reliability, customers and money.", minutes: 1,
    steps: [
      { route: "/analytics/availability", target: ["avail-summary", "header"], mood: "point", title: "How reliable is your network?",
        body: "Availability by router, area and router model. If one area keeps dropping, it's often power or the backhaul, not the router." },
      { route: "/analytics/availability", target: ["downtime-log", "header"], mood: "think", title: "Every outage, recorded",
        body: "How long each one lasted and how urgent it was. Urgency grows with time down and how many customers are affected." },
      { route: "/analytics/availability?tab=customers", target: ["attention", "health-summary", "header"], mood: "point", title: "Who's having a bad time",
        body: "Every minute Syltech checks who's online on your routers. Weak Wi-Fi, a connection that keeps dropping, or someone who paid but isn't connected shows up here in plain words.",
        tip: "Call them before they call you. A quick “we noticed your Wi-Fi is weak” keeps customers loyal." },
      { route: "/analytics/customers", target: ["cust-summary", "header"], mood: "point", title: "Your customers in numbers",
        body: "Who's paying now, who's about to run out, who didn't renew, and where your customers are." },
      { route: "/analytics/payments", target: ["paya-summary", "header"], mood: "point", title: "And your money",
        body: "Sales by day, your best-selling packages, and why payments fail, all in one place." },
    ],
  },
  {
    id: "tickets", section: ["tickets", "syltech_support"], title: "Tickets", blurb: "Never forget a customer's problem.", minutes: 1,
    steps: [
      { route: "/tickets/customers", target: ["ticket-new", "header"], mood: "point", title: "Log every problem",
        body: "When a customer calls (“no internet since morning”), open a ticket. Add notes as you work on it and resolve it when it's fixed." },
      { route: "/tickets/customers", target: ["ticket-summary", "header"], mood: "think", title: "See what's waiting",
        body: "Open, being worked on, resolved, and how fast your team usually fixes things.",
        tip: "If the problem was on your side, close the ticket with a goodwill voucher." },
      { route: "/tickets/syltech", target: ["actions", "header"], mood: "wave", title: "Need Syltech's help?",
        body: "Under Syltech support, send us a request about a router, payments, SMS or your bill. Our reply comes here, in the bell and by email." },
    ],
  },
  {
    id: "sms", section: "sms", title: "SMS and broadcasts", blurb: "Automatic messages and offers.", minutes: 1,
    steps: [
      { route: "/settings/sms", target: ["sms-config", "sms-tabs"], mood: "point", title: "Connect your SMS provider",
        body: "Pick your provider, enter your account details and send a test. Then messages go out by themselves: payment received, expiring soon, package ended." },
      { route: "/settings/sms", target: ["sms-tab-templates", "sms-tabs"], mood: "think", title: "Say it your way",
        body: "Under Messages you can reword each automatic message, or switch one off." },
      { route: "/analytics/customers?tab=broadcasts", target: ["broadcast-form", "header"], mood: "wave", title: "Broadcasts",
        body: "Send one SMS to many customers: a new offer, planned maintenance. Choose an area or a package. It sends in the background, and the bell tells you when it's done.",
        tip: "Only customers on packages with broadcasts switched on receive them." },
    ],
  },
  {
    id: "settings", title: "Settings and billing", blurb: "Your team, your workspace, your bill.", minutes: 1,
    steps: [
      { route: "/settings", target: ["workspace", "settings-tabs"], mood: "point", title: "Your workspace",
        body: "Your business details, your workspace ID (used on your hotspot page), add-ons like vouchers and SMS, and your team with their roles." },
      { route: "/settings/team", target: ["team-invite", "settings-tabs"], mood: "point", title: "Bring in your team",
        body: "With Team switched on, invite staff with their own sign-in and a role: admin, customer support, finance or technician. Each sees only their part of Syltech.",
        tip: "Team is billed per staff member each month; you see the rate before switching it on." },
      { route: "/settings/notifications", target: ["notify-email", "settings-tabs"], mood: "think", title: "Alerts by email",
        body: "Every alert appears in the bell. Choose which ones also come by email (outages to technicians, invoices to finance), and whether customers get receipts by email." },
      { route: "/settings/billing", target: ["billing", "settings-tabs"], mood: "think", title: "Your Syltech bill",
        body: "Based on how many subscribers you have. SMS you send through Syltech and Team members appear as their own lines.",
        tip: "Open an invoice to pay by M-Pesa prompt or at Syltech's till/paybill. On a free trial? Pay this month's bill so far from here to keep going when it ends. If it ends unpaid, the dashboard opens only Billing and Syltech support until you pay." },
      { route: "/settings/qr", target: ["qr-packages", "settings-tabs"], mood: "point", title: "QR codes to share",
        body: "One code opens your packages page, the other joins your Wi-Fi by itself. Print a poster for the shop counter, or download the picture for WhatsApp and flyers.",
        tip: "Renamed your Wi-Fi? Print the Wi-Fi code again: it carries the name." },
      { route: "/settings", target: ["wifi-name", "workspace"], mood: "point", title: "Your Wi-Fi name",
        body: "What customers see in their device's Wi-Fi list: your business name unless you change it. Press “Update all routers” and Syltech renames the Wi-Fi on each of them. A router can have its own name on its page, for example with the area added.",
        tip: "Renaming makes phones see a new network, so customers join it once. Pick a name you'll keep." },
      { route: "/settings/activity", target: ["activity", "settings-tabs"], mood: "point", title: "Who did what",
        body: "Every change your team makes is written down here: routers, packages, customers moved, passwords viewed, sign-ins. Filter by area, person or dates, and download it.",
        tip: "Only you and your admins can see it, and nobody can edit it." },
    ],
  },
];

export const chapter = (id: string) => CHAPTERS.find((c) => c.id === id);

/** The page a route belongs to, for skipping steps outside someone's role (mirrors apps/accounts/roles.py). */
const ROUTE_SECTIONS: [string, string][] = [
  ["/routers", "routers"], ["/monitor", "availability"], ["/speed-test", "availability"], ["/packages", "packages"], ["/subscribers", "subscribers"], ["/payments", "payments"],
  ["/vouchers", "vouchers"], ["/analytics/availability", "availability"], ["/analytics/customers", "customer_analytics"],
  ["/analytics/payments", "payment_analytics"], ["/tickets", "tickets"], ["/settings/payments", "payment_settings"],
  ["/settings/sms", "sms"], ["/settings/billing", "billing"], ["/settings/team", "team"], ["/settings/activity", "activity"],
  ["/settings/notifications", "notify_settings"], ["/tickets/syltech", "syltech_support"],
  ["/platform/inbox", "inbox"],
  ["/platform/network", "network"], ["/platform/isps", "isps"], ["/platform/billing", "billing"], ["/platform/tariff", "tariff"],
  ["/platform/tiers", "tariff"], ["/platform/content", "content"], ["/platform/sms", "sms"], ["/platform/staff", "staff"], ["/platform/activity", "activity"], ["/platform/health", "health"],
  ["/platform/settings/security", "security"], ["/platform/settings/router-setup", "router_setup"], ["/platform/settings", "payments"],
];

export function routeSection(route?: string): string | null {
  if (!route) return null;
  const path = route.split("?")[0];
  let best: [string, string] | null = null;
  for (const r of ROUTE_SECTIONS) if ((path === r[0] || path.startsWith(r[0] + "/")) && (!best || r[0].length > best[0].length)) best = r;
  return best ? best[1] : null;
}

/** The chapters (and steps) this person can follow, given their access table. */
export function chaptersFor(list: Chapter[], access: Record<string, string> | null, role?: string): Chapter[] {
  const ok = (sec: string | null) => !access || sec === null || sec in access;
  const has = (c: Chapter) => !access || !c.section || (Array.isArray(c.section) ? c.section.some((x) => x in access) : c.section in access);
  const forRole = (st: Step): Step => {
    const o = role ? st.as?.[role] : undefined;
    return o ? { ...st, ...o, tip: o.tip === "" ? undefined : o.tip ?? st.tip } : st;
  };
  return list
    .filter(has)
    .map((c) => ({ ...c, steps: c.steps.filter((st) => ok(routeSection(st.route))).map(forRole) }))
    .filter((c) => c.steps.length > 0);
}

/** Syltech's own console, one chapter per area; each person sees the ones their role covers. */
export const PLATFORM_CHAPTERS: Chapter[] = [
  {
    id: "p_start", title: "The platform console", blurb: "Where things are, and what your role covers.", minutes: 1,
    steps: [
      { route: "/platform/overview", target: ["nav", "menu"], mood: "point", title: "Your part of Syltech",
        body: "The menu shows only what your role covers. Network admins see the network, finance sees billing and the tariff, tech sees the integrations, support sees ISPs and site content.",
        as: { super_admin: { title: "All of Syltech",
          body: "As a super admin you see every area: the inbox, network, ISPs, billing, integrations, site content and staff. Others on the team see only their part, set by the role you give them." } } },
      { route: "/platform/overview", target: ["header"], mood: "wave", title: "The overview",
        body: "How many ISPs are active out of the total, routers online and customers served, at a glance. Pick a region to see only the ISPs with routers in that county.",
        tip: "Need a page your role doesn't include? Ask a super admin to change your role under Staff.",
        as: { super_admin: { tip: "Roles are yours to give: change what someone sees under Staff." } } },
    ],
  },
  {
    id: "p_inbox", section: "inbox", title: "The inbox", blurb: "Requests from ISPs.", minutes: 1,
    steps: [
      { route: "/platform/inbox", target: ["header"], mood: "point", title: "Requests from ISPs",
        body: "ISPs ask for help here, and failed SMS tests can be reported straight in. Each request goes to the team it concerns: routers to network, SMS and payments to tech, the bill to finance." },
      { route: "/platform/inbox", target: ["header"], mood: "think", title: "Answer, note, forward",
        body: "Take a ticket, reply (the ISP sees it) or add an internal note (they don't). Customer support forwards tickets between teams; anyone can hand one back to support.",
        tip: "Mark it resolved when it's done. If the ISP replies, it opens again by itself." },
    ],
  },
  {
    id: "p_network", section: "network", title: "The network", blurb: "Every ISP's routers, what's down.", minutes: 1,
    steps: [
      { route: "/platform/network", target: ["p-network-map", "header"], mood: "point", title: "Kenya, county by county",
        body: "Shading shows where routers are; a red edge means something is down there. Pick a county to see its wards and each router at its exact spot, then a ward to narrow the list below.",
        tip: "Hover an area or a pin for its numbers." },
      { route: "/platform/network", target: ["header"], mood: "point", title: "Every router, one list",
        body: "All routers by default, down ones first with the longest outage at the top, with the ISP, county and ward. Filter by status, or by area from the map. A router an ISP switched off isn't counted as down." },
      { route: "/platform/network", target: ["header"], mood: "think", title: "Not connected yet",
        body: "Routers an ISP added but never finished setting up. A short call often gets them online.",
        tip: "Many routers down in one area at once usually means power or the upstream link, not the ISP." },
    ],
  },
  {
    id: "p_isps", section: "isps", title: "ISPs", blurb: "The businesses on Syltech.", minutes: 1,
    steps: [
      { route: "/platform/isps", target: ["header"], mood: "point", title: "Every ISP",
        body: "Their plan, status, and free trial or payment. Open a row to see how far their setup has got (joined, router online, hotspot, packages, payments, on the map), mark them paid, give more trial time, or send a new invitation." },
      { route: "/platform/isps", target: ["add-isp", "header"], mood: "point", title: "Add an ISP yourself",
        body: "Fill in the business and owner. Choose “Already paid” for an ISP that paid before (no trial), or give a free trial of any length. The owner gets an email to choose their password, and you get the link once to send by WhatsApp.",
        tip: "Minutes work for the trial too: handy for testing the lock." },
      { route: "/platform/isps", target: ["isp-setup-open", "header"], mood: "cheer", title: "Set them up, step by step",
        body: "After adding an ISP (or from any ISP's row), “Continue their setup” opens their steps: business, router, payments, packages, go live. Add their router and copy the script, connect their M-Pesa and create packages for them. Each finished step is ticked and celebrated, and it shows how many are left.",
        tip: "You work on their own settings, so they see the same progress when they sign in. Changes show in their activity as made via Syltech. Their team stays theirs to manage." },
      { route: "/platform/isps", target: ["isp-setup-open", "header"], mood: "point", title: "Or leave the rest to them",
        body: "The setup page lists the steps still missing. Stop wherever suits you (packages and prices are often best left to the owner) and press “Leave the rest to them”: they get a message under Tickets → Syltech support, an alert and an email, and their setup guide opens at the next step.",
        tip: "Their replies land in your Inbox like any support request." },
    ],
  },
  {
    id: "p_money", section: ["billing", "tariff"], title: "Billing and the tariff", blurb: "What ISPs pay and how.", minutes: 1,
    steps: [
      { route: "/platform/billing", target: ["header"], mood: "point", title: "Invoices",
        body: "One invoice per ISP per month: the PPPoE and hotspot tariff, plus SMS and Team if they use them. Record payments and reverse mistakes here.",
        tip: "ISPs can pay at Syltech's till or paybill from the M-Pesa menu (account: the invoice number). A payment that matches no invoice shows at the top here; type the invoice number to apply it." },
      { route: "/platform/tariff", target: ["header"], mood: "think", title: "The tariff and add-on rates",
        body: "Bands by number of customers, and the rates for paid add-ons. ISPs see a rate and agree to it before an add-on is switched on." },
    ],
  },
  {
    id: "p_integrations", section: ["sms", "security", "router_setup"], title: "Integrations", blurb: "SMS providers, payments, security, router setup.", minutes: 1,
    steps: [
      { route: "/platform/sms", target: ["header"], mood: "point", title: "SMS providers",
        body: "Add a provider from its curl example, test it with real details, then verify it. Only verified providers reach ISPs." },
      { route: "/platform/settings", target: ["header"], mood: "point", title: "Syltech's payment account",
        body: "Where ISPs pay their Syltech bill: an M-Pesa prompt, Syltech's till or paybill from the M-Pesa menu, or both. Turn on till/paybill payments and press Test to see a payment arrive." },
      { route: "/platform/settings/security", target: ["header"], mood: "think", title: "Keys and payment mode",
        body: "Key rotation, and test mode for payments (token charges while testing with real phones)." },
      { route: "/platform/settings/security", target: ["customer-sign-in", "header"], mood: "point", title: "Customer sign-in by SMS",
        body: "Off by default. While it's off, customers sign in to their account with their username and password or their Wi-Fi login code. Switch it on to also let them ask for a 6-digit code by SMS, sent through their provider's SMS account." },
      { route: "/platform/settings/router-setup", target: ["header"], mood: "point", title: "Router setup",
        body: "The scripts ISPs paste into their routers, and the hotspot sign-in page Syltech puts on them. If a RouterOS update needs a tweak, change it here: it's checked before saving, previewed with sample values, and every version can be restored.",
        tip: "A change applies to routers set up from then on. Routers already connected keep working as they are." },
    ],
  },
  {
    id: "p_content", section: "content", title: "Site content", blurb: "Guides, FAQs and provider search.", minutes: 1,
    steps: [
      { route: "/platform/content", target: ["header"], mood: "point", title: "What the public sees",
        body: "Guides and FAQs on the website, and who appears in the provider search (for example ISPs that haven't set up M-Pesa yet)." },
      { route: "/platform/content", target: ["header"], mood: "think", title: "ISP sign-up and the free trial",
        body: "Under “ISP sign-up”: whether anyone can sign up or it's by invitation, and how long new ISPs try Syltech free (5 days unless you change it). When an unpaid trial ends, the ISP's dashboard is locked except billing and support, and its hotspot page stops selling, until it pays." },
    ],
  },
  {
    id: "p_staff", section: "staff", title: "Staff", blurb: "Syltech's team and their roles.", minutes: 1,
    steps: [
      { route: "/platform/staff", target: ["header"], mood: "point", title: "Your team",
        body: "Invite someone with a role, send them their link, change roles or remove access. There's always at least one super admin.",
        as: { super_admin: { body: "Invite someone with a role, send them their link, change roles or remove access. You can't remove the last super admin, so Syltech is never locked out." } } },
    ],
  },
  {
    id: "p_activity", section: "activity", title: "Activity", blurb: "Everything done on Syltech.", minutes: 1,
    steps: [
      { route: "/platform/activity", target: ["p-activity", "header"], mood: "point", title: "Who did what, everywhere",
        body: "Every change by ISPs and by the Syltech team, newest first and grouped by day: plans changed, routers added, keys rotated, sign-ins. Filter by area, person, dates or ISP name.",
        tip: "It can't be edited, so it's the record to check when something changed and nobody remembers why." },
    ],
  },
  {
    id: "p_health", section: "health", title: "Health", blurb: "The server, crashes and alerts.", minutes: 2,
    steps: [
      { route: "/platform/health", target: ["p-health-now", "header"], mood: "point", title: "The server right now",
        body: "CPU, memory and disk of the whole server, and syld's own memory, uptime and database round trip. It refreshes every 15 seconds; the small lines show the last hour." },
      { route: "/platform/health", target: ["p-health-history", "header"], mood: "think", title: "The last 30 days",
        body: "One point a minute is kept for 30 days. The dashed red line is where an alert goes out: memory or disk over 85%, CPU over 90% for 5 minutes.",
        tip: "A slow climb in memory or disk over days is the early warning to resize before anything breaks." },
      { route: "/platform/health", target: ["p-health-crashes", "header"], mood: "point", title: "Crashes and alerts",
        body: "Every crash is recorded with its stack trace (open one to read it): during a request, in a background job, or syld stopping without shutting down. Alerts are emailed to super admins and tech staff once when a problem starts and once when it clears." },
      { route: "/platform/health", target: ["p-health-endpoints", "header"], mood: "point", title: "Which pages are slow",
        body: "Every API endpoint since syld started, busiest first: how often it's called, how long it takes, and how often it failed. The newest errors and slow requests are listed under it." },
    ],
  },
];
