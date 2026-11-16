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
};

export type ChapterId = "start" | "routers" | "packages" | "customers" | "payments" | "vouchers" | "analytics" | "tickets" | "sms" | "settings";

export type Chapter = { id: ChapterId; title: string; blurb: string; minutes: number; steps: Step[] };

export const CHAPTERS: Chapter[] = [
  {
    id: "start", title: "Find your way around", blurb: "The menu, alerts, and the order to set things up.", minutes: 1,
    steps: [
      { route: "/overview", target: ["nav", "menu"], mood: "point", title: "Everything starts from this menu",
        body: "Day-to-day work is at the top: routers, packages, subscribers and payments. Analytics and tickets are below them, and Settings sits at the bottom." },
      { route: "/overview", target: ["network", "setup"], mood: "point", title: "Your network at a glance",
        body: "Each router appears here. Green means online. If one goes down, it jumps to the top of this page with how many customers it affects." },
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
    ],
  },
  {
    id: "routers", title: "Connect a router", blurb: "Add a MikroTik and get it online.", minutes: 1,
    steps: [
      { route: "/routers", target: "actions", mood: "point", click: "Tap “Add a router”", title: "Start with your router",
        body: "Everything else (packages, customers, payments) runs through your routers, so this comes first." },
      { route: "/routers/new", target: ["router-name", "router-form"], mood: "point", title: "Name it like your team does",
        body: "For example “Kahawa West tower”, and where it's installed. The location helps you spot outages by area later." },
      { route: "/routers/new", target: ["router-mode", "router-form"], mood: "point", title: "Who will it serve?",
        body: "Hotspot customers buy time on shared Wi-Fi. PPPoE customers are homes and businesses with their own login. One router can do both." },
      { route: "/routers/new", target: ["router-save", "router-form"], mood: "think", title: "Then paste one script",
        body: "After saving, you get a script to paste into WinBox → New Terminal. The router connects to Syltech through its own secure tunnel. You don't need to open anything on your firewall.",
        tip: "You can leave this form now. Nothing is saved until you press the button." },
      { route: "/routers", target: ["fleet", "header"], mood: "point", title: "Watch them here",
        body: "Each router shows whether it's online, how busy it is and how many customers it has. Open one to see its reliability and to place it on the map.",
        tip: "Not using a router any more? Switch it off on its page. It stops alerts and leaves your map, and its history is kept." },
    ],
  },
  {
    id: "packages", title: "Speeds and packages", blurb: "What you sell and for how much.", minutes: 1,
    steps: [
      { route: "/packages", target: "tab-speeds", mood: "point", title: "First, speeds",
        body: "A speed is just a limit, like 5 Mbps down and 2 Mbps up. Make a few once and reuse them in many packages." },
      { route: "/packages", target: "actions", mood: "point", title: "Then packages",
        body: "A package is a speed, a price and how long it lasts. Hotspot packages are for Wi-Fi buyers. PPPoE packages are monthly plans for homes and businesses.",
        tip: "No speed yet? The package form lets you make one on the spot and carries on where you left off." },
      { route: "/packages", target: ["sync", "header"], mood: "think", title: "Syltech puts them on your routers",
        body: "Each package becomes a profile on your routers by itself. If a router is offline, it catches up when it's back, and this strip shows it." },
      { route: "/packages", target: ["package-list", "tab-hotspot"], mood: "wave", title: "Tip: what sells",
        body: "Short, cheap hotspot packages (an hour for KES 10–20) sell the most. A weekly package keeps regulars coming back without paying every day." },
    ],
  },
  {
    id: "customers", title: "Customers", blurb: "Add home customers and keep them renewing.", minutes: 1,
    steps: [
      { route: "/subscribers", target: "actions", mood: "point", title: "Add home customers here",
        body: "PPPoE customers get a username and password on your router. Hotspot customers appear by themselves when they pay on your hotspot page." },
      { route: "/subscribers", target: ["filters", "header"], mood: "point", title: "Know who's about to run out",
        body: "“Expiring” shows who runs out soon, so you can remind them before they leave. With SMS set up, Syltech reminds them for you." },
      { route: "/subscribers", target: ["sub-list", "header"], mood: "think", title: "Open a customer for everything else",
        body: "Extend or change their package, take a cash payment, see their M-Pesa history, or open a ticket when they report a problem.",
        tip: "Customers who keep renewing are gold. Analytics → Customers shows how many come back to buy again." },
    ],
  },
  {
    id: "payments", title: "Getting paid", blurb: "M-Pesa in, packages on, automatically.", minutes: 1,
    steps: [
      { route: "/settings/payments", target: ["mpesa", "settings-tabs"], mood: "point", title: "Connect your M-Pesa",
        body: "Add your till or paybill here. Your keys are encrypted, and Syltech never shows them again." },
      { route: "/payments", target: ["pay-summary", "header"], mood: "point", title: "Every payment, as it happens",
        body: "When M-Pesa confirms a payment, the package switches on by itself. Nobody has to do anything." },
      { route: "/payments", target: ["pay-status", "header"], mood: "think", title: "When a payment fails",
        body: "Each failed payment shows why: cancelled, wrong PIN or not enough money. That answers most “I paid but…” calls in seconds.",
        tip: "Paid but not connected? Check here first, then issue a voucher so they're back online while you look into it." },
    ],
  },
  {
    id: "vouchers", title: "Vouchers", blurb: "Codes for shops, cash, and saying sorry.", minutes: 1,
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
    id: "analytics", title: "Analytics", blurb: "Reliability, customers and money.", minutes: 1,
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
    id: "tickets", title: "Tickets", blurb: "Never forget a customer's problem.", minutes: 1,
    steps: [
      { route: "/tickets/customers", target: ["ticket-new", "header"], mood: "point", title: "Log every problem",
        body: "When a customer calls (“no internet since morning”), open a ticket. Add notes as you work on it and resolve it when it's fixed." },
      { route: "/tickets/customers", target: ["ticket-summary", "header"], mood: "think", title: "See what's waiting",
        body: "Open, being worked on, resolved, and how fast your team usually fixes things.",
        tip: "If the problem was on your side, close the ticket with a goodwill voucher." },
    ],
  },
  {
    id: "sms", title: "SMS and broadcasts", blurb: "Automatic messages and offers.", minutes: 1,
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
      { route: "/settings/billing", target: ["billing", "settings-tabs"], mood: "think", title: "Your Syltech bill",
        body: "Based on how many subscribers you have. Any SMS you send through Syltech appears as its own line." },
    ],
  },
];

export const chapter = (id: string) => CHAPTERS.find((c) => c.id === id);
