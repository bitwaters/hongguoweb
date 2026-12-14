"""Loopback-only backend smoke test. Never logs cookies or upstream URLs."""
import argparse
import json
import os
import sys
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

BASE = "http://127.0.0.1:8080"
SERIES = "7714345386122431512"


def check(condition, message):
    if not condition:
        sys.exit(message)


def request(label, path, body=None, status=200, cookie=None, image=False):
    headers = {}
    if body is not None:
        headers["Origin"] = os.environ["PUBLIC_ORIGIN"]
        headers["Content-Type"] = "application/json"
        body = json.dumps(body).encode()
    if cookie:
        headers["Cookie"] = cookie
    req = Request(BASE + path, data=body, headers=headers)
    try:
        response = urlopen(req, timeout=35)
    except HTTPError as e:
        response = e
    with response:
        print(label, response.status, flush=True)
        check(response.status == status, label + " unexpected HTTP status")
        if image:
            check(response.headers.get_content_maintype() == "image" and response.read(1), "invalid image")
            return
        payload = json.load(response)
        if label == "device":
            header = response.headers.get("Set-Cookie", "")
            check("HttpOnly" in header and "SameSite=Lax" in header, "invalid cookie")
            if os.environ.get("DEV_INSECURE_COOKIE", "false") == "false":
                check(header.startswith("__Host-") and "Secure" in header, "missing secure cookie")
            return header.split(";", 1)[0]
        return payload.get("data", payload)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--online", action="store_true", help="include public catalog and playback metadata")
    args = parser.parse_args()
    check(request("health", "/health")["status"] == "ok", "bad health")
    request("anonymous", "/api/history", status=401)
    cookie = request("device", "/api/device", {})
    request("history", "/api/history", cookie=cookie)
    request("favorites", "/api/favorites", cookie=cookie)
    if not args.online:
        return
    detail = request("detail", "/api/series/" + SERIES)
    check(detail["series_id"] == SERIES and detail["title"], "invalid detail")
    playable = [e for e in detail["episodes"] if e["playable"]]
    print("episodes", len(detail["episodes"]), "playable", len(playable))
    check(playable, "no playable episodes")
    path = "/api/episodes/" + playable[0]["episode_id"] + "/resolve"
    plan = request("resolve", path, {"supportHevc": True, "capabilities": {"nativeHls": True}})
    check(plan["playUrl"].startswith(("/api/stream/", "/api/hls/")), "invalid plan")
    print("mode", plan["mode"], "quality", plan["quality"])
    for label, url in [("catalog", "/api/catalog?tab=all"),
                       ("search", "/api/search?" + urlencode({"q": detail["title"]}))]:
        page = request(label, url)
        check(page["items"], label + " empty")
        if page["nextCursor"]:
            url += "&" + urlencode({"cursor": page["nextCursor"]})
            second = request(label + " page 2", url)
            check(second == request(label + " replay", url), "replay mismatch")
            ids = [row["series_id"] for row in page["items"] + second["items"]]
            check(len(ids) == len(set(ids)), "duplicate result")
    check(detail["cover_url"].startswith("/api/img?"), "missing cover")
    request("cover", detail["cover_url"], image=True)


if __name__ == "__main__":
    main()
