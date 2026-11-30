import { NextResponse, type NextRequest } from "next/server";

// Cheap gate only: the API is the real authority. The *_session cookies are non-secret hints that a
// refresh token exists (refresh cookies are only sent to the auth endpoints). An expired access token
// is renewed by the API client on the first 401.
//
// Two separate sessions: ISP dashboard (/login) and Syltech's platform console (/platform/login).
// Public pages: sign-in, the customer hotspot portal and customer account (own sign-in), and the marketing site.
const ISP_PUBLIC = ["/login", "/signup", "/join", "/forgot", "/reset", "/portal/", "/account/", "/guides", "/find", "/privacy", "/terms"];
const PLATFORM_LOGIN = "/platform/login";
const PLATFORM_PUBLIC = [PLATFORM_LOGIN, "/platform/join", "/platform/forgot", "/platform/reset"]; // invitation links work before there's a session

export function middleware(req: NextRequest) {
  const { pathname } = req.nextUrl;
  const isPlatform = pathname === "/platform" || pathname.startsWith("/platform/");

  if (isPlatform) {
    if (PLATFORM_PUBLIC.includes(pathname)) return NextResponse.next();
    const has = req.cookies.has("syl_padmin_access") || req.cookies.has("syl_padmin_session");
    if (!has) {
      const url = new URL(PLATFORM_LOGIN, req.url);
      url.searchParams.set("next", pathname);
      return NextResponse.redirect(url);
    }
    if (pathname === "/platform") return NextResponse.redirect(new URL("/platform/overview", req.url));
    return NextResponse.next();
  }

  // Test bench (hotspot simulator, test phone): local development only, never in a production build.
  if (pathname === "/dev" || pathname.startsWith("/dev/")) {
    return process.env.NODE_ENV === "production" ? new NextResponse(null, { status: 404 }) : NextResponse.next();
  }

  const hasSession = req.cookies.has("syl_access") || req.cookies.has("syl_session");
  if (pathname === "/") return NextResponse.next(); // landing page, public
  if (!hasSession && !ISP_PUBLIC.some((p) => pathname.startsWith(p))) {
    const url = new URL("/login", req.url);
    url.searchParams.set("next", pathname);
    return NextResponse.redirect(url);
  }
  return NextResponse.next();
}

export const config = {
  matcher: ["/((?!api|django-admin|_next|favicon.ico|.*\\..*).*)"],
};
