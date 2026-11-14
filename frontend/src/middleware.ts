import { NextResponse, type NextRequest } from "next/server";

// Cheap gate only: the API is the real authority. The *_session cookies are non-secret hints that a
// refresh token exists (refresh cookies are only sent to the auth endpoints). An expired access token
// is renewed by the API client on the first 401.
//
// Two separate sessions: ISP dashboard (/login) and Syltech's platform console (/platform/login).
const ISP_PUBLIC = ["/login", "/signup", "/portal/"]; // /portal/: the public hotspot page customers see
const PLATFORM_LOGIN = "/platform/login";

export function middleware(req: NextRequest) {
  const { pathname } = req.nextUrl;
  const isPlatform = pathname === "/platform" || pathname.startsWith("/platform/");

  if (isPlatform) {
    if (pathname === PLATFORM_LOGIN) return NextResponse.next();
    const has = req.cookies.has("syl_padmin_access") || req.cookies.has("syl_padmin_session");
    if (!has) {
      const url = new URL(PLATFORM_LOGIN, req.url);
      url.searchParams.set("next", pathname);
      return NextResponse.redirect(url);
    }
    if (pathname === "/platform") return NextResponse.redirect(new URL("/platform/overview", req.url));
    return NextResponse.next();
  }

  const hasSession = req.cookies.has("syl_access") || req.cookies.has("syl_session");
  if (pathname === "/") {
    return NextResponse.redirect(new URL(hasSession ? "/overview" : "/login", req.url));
  }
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
