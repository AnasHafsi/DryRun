from django.conf import settings


def client_ip(request):
    """Client address for login rate limiting.

    Behind Nginx Proxy Manager the socket address is the proxy, so use X-Real-IP,
    which NPM sets to the real client address and overwrites if the client sends
    one. X-Forwarded-For is not used: NPM appends to it, so clients can spoof it.
    Only trusted when the app is reachable solely through the proxy (HTTPS=1).
    """
    if settings.BEHIND_PROXY:
        real_ip = request.META.get("HTTP_X_REAL_IP", "").strip()
        if real_ip:
            return real_ip
    return request.META.get("REMOTE_ADDR", "")
