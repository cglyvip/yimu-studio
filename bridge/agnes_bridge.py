"""喵剧AI 模型桥接（本地网关，仅实现下述兼容接口）。

喵剧AI 内置模型目录固定、无法在界面新增，且视频走 New API 异步协议。
本服务夹在中间：
  1. 提供「网关池」——可配任意多个上游（base_url + 多个 API Key 轮换）；
  2. 提供「模型映射表」——把喵剧AI 发来的 model 映射到任意上游模型；
  3. 提供管理 API（/admin/*），供本地网页面板增删改 Key 与模型；
  4. 做协议转换（视频 New API <-> Agnes /v1/videos）。
配置热加载：每次请求读一次磁盘文件，改完配置无需重启。
"""
import copy
import hashlib
import hmac
import json
import secrets
import tempfile
import os
import re
import threading
import urllib.error
import urllib.parse
import urllib.request
from email.parser import BytesParser
from email.policy import default as email_policy
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

BASE_DIR = os.path.dirname(os.path.abspath(__file__))
CONFIG_PATH = os.path.join(BASE_DIR, "agnes_bridge_config.json")
LOG_PATH = os.path.join(BASE_DIR, "agnes_bridge.log")
LOG_LOCK = threading.Lock()
KEY_COUNTER = {}
KEY_LOCK = threading.Lock()
CONFIG_LOCK = threading.RLock()
STATE_LOCK = threading.RLock()
STATE_PATH = os.path.join(BASE_DIR, "agnes_bridge_state.json")
PANEL_PATH = os.path.join(BASE_DIR, "模型管理面板.html")
ADMIN_HOSTS = {"localhost:8765", "127.0.0.1:8765"}
MASK_PREFIX = "opaque-key:"
VIDEO_RATIOS = ("21:9", "16:9", "4:3", "1:1", "3:4", "9:16")


def log(msg):
    line = f"[{threading.current_thread().name}] {msg}\n"
    with LOG_LOCK:
        with open(LOG_PATH, "a", encoding="utf-8") as f:
            f.write(line)
    print(line, end="")


def atomic_json(path, data):
    fd, tmp = tempfile.mkstemp(dir=os.path.dirname(path), prefix=".bridge-", suffix=".tmp")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(data, f, ensure_ascii=False, indent=2)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def load_state():
    # 调用方持有 STATE_LOCK；状态损坏时不可重建并误投任务。
    if not os.path.exists(STATE_PATH):
        state = {"mask_secret": secrets.token_hex(32), "tasks": {}}
        atomic_json(STATE_PATH, state)
        return state
    with open(STATE_PATH, encoding="utf-8") as f:
        state = json.load(f)
    if (not isinstance(state, dict) or not isinstance(state.get("mask_secret"), str)
            or len(state["mask_secret"]) != 64 or not isinstance(state.get("tasks"), dict)):
        raise ValueError("桥接状态文件无效，请检查状态文件")
    return state


def key_token(gid, key, secret):
    message = json.dumps([gid, key], ensure_ascii=False).encode("utf-8")
    return MASK_PREFIX + hmac.new(secret.encode("ascii"), message, hashlib.sha256).hexdigest()


def validate_config(cfg):
    if not isinstance(cfg, dict):
        raise ValueError("配置必须是 JSON 对象")
    if type(cfg.get("port", 8765)) is not int or cfg.get("port", 8765) != 8765:
        raise ValueError("桥接端口必须为 8765")
    if cfg.get("default_image_size", "2K") not in ("1K", "2K", "3K", "4K"):
        raise ValueError("default_image_size 必须为 1K/2K/3K/4K")
    gateways, models = cfg.get("gateways"), cfg.get("models")
    if not isinstance(gateways, list) or not gateways:
        raise ValueError("至少需要一个有效网关")
    if not isinstance(models, list):
        raise ValueError("models 必须是数组")
    ids = set()
    def required(obj, field, label):
        value = obj.get(field)
        if not isinstance(value, str) or not value.strip() or value != value.strip():
            raise ValueError(label + "不能为空或带首尾空格")
        return value
    for g in gateways:
        if not isinstance(g, dict):
            raise ValueError("网关必须是对象")
        gid = required(g, "id", "网关 ID")
        if gid in ids:
            raise ValueError("网关 ID 重复")
        ids.add(gid)
        base = required(g, "base_url", "网关地址")
        try:
            url = urllib.parse.urlsplit(base)
            valid = (url.scheme in ("http", "https") and url.hostname and url.port != 0
                     and not url.username and not url.password and not url.query and not url.fragment
                     and not any(c.isspace() or ord(c) < 32 for c in base) and "\\" not in base)
        except ValueError:
            valid = False
        if not valid:
            raise ValueError("网关地址必须是无凭据、查询或片段的 HTTP(S) URL")
        keys = g.get("api_keys")
        if not isinstance(keys, list) or any(
                not isinstance(k, str) or not k.strip() or k != k.strip()
                or any(ord(c) < 32 or ord(c) == 127 for c in k) for k in keys):
            raise ValueError("api_keys 必须是非空密钥字符串数组（允许空数组）")
    mids = set()
    for m in models:
        if not isinstance(m, dict):
            raise ValueError("模型必须是对象")
        mid = required(m, "id", "模型 ID")
        if mid in mids:
            raise ValueError("模型 ID 重复")
        mids.add(mid)
        required(m, "upstream_model", "上游模型")
        if required(m, "type", "模型类型") not in ("text", "image", "video", "audio"):
            raise ValueError("不支持的模型类型")
        if required(m, "gateway", "模型网关") not in ids:
            raise ValueError("模型引用了不存在的网关")
        path = required(m, "path", "模型路径")
        if (not path.startswith("/") or path.startswith("//") or "?" in path or "#" in path
                or "\\" in path or any(c.isspace() or ord(c) < 32 for c in path)):
            raise ValueError("模型路径必须是以单个 / 开头的有效路径")
    return cfg


def load_config():
    with CONFIG_LOCK:
        with open(CONFIG_PATH, encoding="utf-8") as f:
            cfg = json.load(f)
        if not isinstance(cfg, dict):
            raise ValueError("配置必须是 JSON 对象")
        cfg.setdefault("port", 8765)
        legacy_gateways = "gateways" not in cfg
        cfg.setdefault("gateways", [])
        cfg.setdefault("models", [])
        cfg.setdefault("default_image_size", "2K")
        # 仅在未提供 gateways 字段的旧配置中迁移，避免删除网关后意外复活。
        if legacy_gateways and cfg.get("agnes_base"):
            cfg["gateways"] = [{"id": "default", "name": "默认网关",
                                "base_url": cfg["agnes_base"],
                                "api_keys": [k for k in [cfg.get("agnes_api_key")] if k]}]
        return validate_config(cfg)


def public_config(cfg):
    safe = copy.deepcopy(cfg)
    safe.pop("agnes_api_key", None)
    with STATE_LOCK:
        secret = load_state()["mask_secret"]
    for g in safe["gateways"]:
        g["api_keys"] = [key_token(g["id"], k, secret) for k in g["api_keys"]]
    return safe


def save_config(cfg):
    with CONFIG_LOCK:
        current = load_config()
        candidate = copy.deepcopy(cfg)
        validate_config(candidate)
        with STATE_LOCK:
            secret = load_state()["mask_secret"]
        tokens = {g["id"]: {key_token(g["id"], k, secret): k for k in g["api_keys"]}
                  for g in current["gateways"]}
        for g in candidate["gateways"]:
            restored = []
            for key in g["api_keys"]:
                if key.startswith(MASK_PREFIX):
                    original = tokens.get(g["id"], {}).get(key)
                    if original is None:
                        raise ValueError("密钥掩码已失效或不属于该网关，请重新载入配置")
                    restored.append(original)
                else:
                    restored.append(key)
            g["api_keys"] = restored
        # 旧版凭据不接受客户端回写，也不向客户端公开。
        candidate.pop("agnes_api_key", None)
        if "agnes_api_key" in current:
            candidate["agnes_api_key"] = current["agnes_api_key"]
        validate_config(candidate)
        atomic_json(CONFIG_PATH, candidate)
        return public_config(candidate)


def remember_task(vid, gateway, upstream_model):
    if not isinstance(vid, str) or not vid.strip():
        raise ValueError("上游返回的任务 ID 无效")
    route = {"gateway": gateway["id"], "base_url": gateway["base_url"],
             "upstream_model": upstream_model}
    with STATE_LOCK:
        state = load_state()
        if vid in state["tasks"]:
            raise ValueError("上游任务 ID 重复，无法安全区分任务")
        state["tasks"][vid] = route
        atomic_json(STATE_PATH, state)


def task_route(vid):
    with STATE_LOCK:
        return copy.deepcopy(load_state()["tasks"].get(vid))


def pick_gateway(gid, cfg):
    for g in cfg["gateways"]:
        if g.get("id") == gid:
            return g
    if gid is not None:
        raise ValueError("指定网关不存在，拒绝回退到其他网关")
    if not cfg["gateways"]:
        raise ValueError("没有可用网关")
    return cfg["gateways"][0]


def pick_key(gateway):
    keys = [k for k in gateway.get("api_keys", []) if k and k.strip()]
    if not keys:
        return ""
    with KEY_LOCK:
        n = KEY_COUNTER.get(gateway.get("id", ""), 0)
        KEY_COUNTER[gateway.get("id", "")] = n + 1
    return keys[n % len(keys)].strip()


def find_model(model_id, cfg):
    for m in cfg["models"]:
        if m.get("id") == model_id:
            return m
    return None


def call_upstream(gateway, path, payload=None, method=None, timeout=300):
    base = gateway.get("base_url", "").rstrip("/")
    url = base + path
    key = pick_key(gateway)
    data = json.dumps(payload, ensure_ascii=False).encode("utf-8") if payload is not None else None
    headers = {"Content-Type": "application/json"}
    if key:
        headers["Authorization"] = "Bearer " + key
    req = urllib.request.Request(url, data=data, headers=headers, method=method or ("POST" if data else "GET"))
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return 200, r.read()
    except urllib.error.HTTPError as e:
        raw = e.read()
        log(f"上游 HTTP {e.code}")
        return e.code, raw
    except Exception as e:
        log("上游请求失败")
        return 502, json.dumps({"error": {"message": "上游连接失败"}}).encode()


def json_response(handler, code, obj):
    body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
    handler.send_response(code)
    handler.send_header("Content-Type", "application/json; charset=utf-8")
    handler.send_header("Content-Length", str(len(body)))
    handler.send_header("Cache-Control", "no-store")
    handler.send_header("X-Content-Type-Options", "nosniff")
    handler.end_headers()
    handler.wfile.write(body)


def ratio_from_size(size, cfg):
    if not isinstance(size, str):
        return None, None
    if re.fullmatch(r"\d+:\d+", size):
        return size, cfg["default_image_size"]
    m = re.fullmatch(r"(\d+)\s*[x×]\s*(\d+)", size)
    if not m:
        return None, None
    w, h = int(m.group(1)), int(m.group(2))
    if not w or not h:
        return None, None
    longest = max(w, h)
    tier = "1K" if longest <= 1100 else "2K" if longest <= 2200 else "3K" if longest <= 3300 else "4K"
    from math import gcd
    g = gcd(w, h)
    return f"{w // g}:{h // g}", tier


def agnes_family(upstream_model):
    """根据上游模型名决定用哪套请求参数。Agnes 系走专用转换，其他走 OpenAI 兼容透传。"""
    name = str(upstream_model or "").lower()
    if name.startswith("agnes-image") or "seedream" in name:
        return "agnes_image"
    if name.startswith("agnes-video") or "seedance" in name:
        return "agnes_video"
    return "openai"


def transform_image(body, mapping, cfg):
    body = dict(body or {})
    body["model"] = mapping.get("upstream_model") or body.get("model")
    if agnes_family(mapping.get("upstream_model")) == "agnes_image":
        ratio, tier = ratio_from_size(body.get("size"), cfg)
        if ratio:
            body["ratio"] = ratio
        if tier:
            body["size"] = tier
        refs = []
        for key in ("image", "images", "input_images"):
            v = body.pop(key, None)
            if isinstance(v, list):
                refs.extend(v)
            elif v:
                refs.append(v)
        extra = body.get("extra_body") or {}
        if refs:
            extra["image"] = refs
        extra.setdefault("response_format", "url")
        body["extra_body"] = extra
        body.pop("n", None)
    return body


def transform_video(body, mapping):
    """把喵剧AI 的 Seedance 请求转成 Agnes Video 2.5 系列参数。"""
    body = dict(body or {})
    meta = body.get("metadata") or {}
    prompt = body.get("prompt", "")
    prompt = re.sub(r"@图\s*(\d+)", r"<Picture \1>", prompt)
    prompt = re.sub(r"@音\s*(\d+)", r"<Audio \1>", prompt)
    prompt = re.sub(r"@视\s*\d+", "", prompt)

    images, audios = [], []
    for item in meta.get("content") or []:
        if not isinstance(item, dict):
            continue
        role = str(item.get("role", ""))
        url = (item.get("image_url") or {}).get("url") or (item.get("audio_url") or {}).get("url")
        if not url:
            continue
        (audios if "audio" in role else images).append(url)
    images, audios = images[:5], audios[:3]

    duration = meta.get("duration") or body.get("duration") or 5
    try:
        seconds = str(max(4, min(12, int(duration))))
    except (TypeError, ValueError):
        seconds = "5"
    ratio = str(meta.get("ratio") or body.get("ratio") or "16:9")
    if ratio not in VIDEO_RATIOS:
        ratio = "16:9"
    mode = "reference" if (images or audios) else "text"

    out = {
        "model": mapping.get("upstream_model") or body.get("model"),
        "prompt": prompt, "mode": mode, "seconds": seconds,
        "size": "720P", "aspect_ratio": ratio, "n": 1,
    }
    if images:
        out["images"] = images
    if audios:
        out["audios"] = audios
    return out


def parse_multipart(handler):
    length = int(handler.headers.get("Content-Length", 0))
    raw = handler.rfile.read(length)
    ctype = handler.headers.get("Content-Type", "")
    msg = BytesParser(policy=email_policy).parsebytes(
        b"Content-Type: " + ctype.encode() + b"\r\nMIME-Version: 1.0\r\n\r\n" + raw)
    fields, files = {}, []
    for part in msg.iter_parts():
        name = part.get_param("name", header="content-disposition")
        if not name:
            continue
        payload = part.get_payload(decode=True)
        if part.get_filename():
            import base64
            mime = part.get_content_type() or "application/octet-stream"
            files.append("data:" + mime + ";base64," + base64.b64encode(payload).decode())
        else:
            fields[name] = payload.decode("utf-8", "ignore")
    return fields, files


class BridgeHandler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        pass

    def admin_allowed(self, write=False):
        hosts = self.headers.get_all("Host", [])
        origins = self.headers.get_all("Origin", [])
        allowed = len(hosts) == 1 and hosts[0] in ADMIN_HOSTS
        if origins:
            allowed = allowed and len(origins) == 1 and origins[0] == "http://" + hosts[0]
        elif write:
            allowed = False
        site = self.headers.get("Sec-Fetch-Site")
        if site and site not in ("same-origin", "none"):
            allowed = False
        if not allowed:
            self.close_connection = True
            json_response(self, 403, {"error": "管理接口仅允许 localhost:8765 或 127.0.0.1:8765 同源访问；写入必须提供同源 Origin"})
        return allowed

    def handle_admin(self, path, write=False):
        if not self.admin_allowed(write):
            return
        try:
            if write and path == "/admin/config":
                if self.headers.get("Content-Type", "").split(";", 1)[0].strip().lower() != "application/json":
                    json_response(self, 415, {"error": "配置必须使用 application/json"})
                    self.close_connection = True
                    return
                length = int(self.headers.get("Content-Length", "0"))
                if not 0 < length <= 1024 * 1024 or self.headers.get("Transfer-Encoding"):
                    raise ValueError("配置请求体长度无效（上限 1 MiB）")
                try:
                    cfg = json.loads(self.rfile.read(length))
                except (ValueError, UnicodeError):
                    raise ValueError("请求体不是有效 JSON") from None
                json_response(self, 200, {"ok": True, "config": save_config(cfg)})
            elif not write and path == "/admin/config":
                with CONFIG_LOCK:
                    safe = public_config(load_config())
                json_response(self, 200, safe)
            elif not write and path == "/admin/ping":
                json_response(self, 200, {"ok": True})
            elif not write and path == "/admin/":
                with open(PANEL_PATH, "rb") as f:
                    raw = f.read()
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(raw)))
                self.send_header("Cache-Control", "no-store")
                self.send_header("X-Frame-Options", "DENY")
                self.send_header("X-Content-Type-Options", "nosniff")
                self.send_header("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
                self.end_headers()
                self.wfile.write(raw)
            else:
                json_response(self, 404, {"error": "管理端点不存在"})
        except ValueError as e:
            self.close_connection = True
            json_response(self, 400, {"error": str(e) if not isinstance(e, json.JSONDecodeError) else "配置或状态 JSON 无效"})
        except OSError:
            json_response(self, 500, {"error": "无法读取或保存配置、面板或状态文件"})

    def do_OPTIONS(self):
        path = urllib.parse.urlsplit(self.path).path
        if path == "/admin" or path.startswith("/admin/"):
            if not self.admin_allowed(write=True):
                return
            self.send_response(204)
            self.send_header("Allow", "GET, PUT, POST, OPTIONS")
            self.send_header("Content-Length", "0")
            self.end_headers()
        else:
            json_response(self, 405, {"error": "不支持跨域预检"})

    def do_GET(self):
        parsed = urllib.parse.urlparse(self.path)
        path = parsed.path
        if path == "/admin" or path.startswith("/admin/"):
            self.handle_admin(path)
            return
        if path.startswith("/v1/video/generations/"):
            self.handle_video_poll(path.rsplit("/", 1)[-1])
            return
        cfg = load_config()
        gw = pick_gateway(None, cfg)
        code, raw = call_upstream(gw, path + ("?" + parsed.query if parsed.query else ""))
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_PUT(self):
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path == "/admin" or parsed.path.startswith("/admin/"):
            self.handle_admin(parsed.path, write=True)
            return
        self.send_response(404)
        self.send_header("Content-Length", "0")
        self.end_headers()

    def do_POST(self):
        parsed = urllib.parse.urlparse(self.path)
        path = parsed.path
        if path == "/admin" or path.startswith("/admin/"):
            self.handle_admin(path, write=True)
            return
        if path in ("/v1/images/generations", "/v1/images/edits"):
            self.handle_image(path)
            return
        if path == "/v1/video/generations":
            self.handle_video_submit()
            return

        length = int(self.headers.get("Content-Length", 0))
        try:
            body = json.loads(self.rfile.read(length) or b"{}")
        except Exception:
            body = {}
        cfg = load_config()
        model_id = body.get("model") if isinstance(body, dict) else None
        mapping = find_model(model_id, cfg) if model_id else None
        if mapping and mapping.get("gateway"):
            gw = pick_gateway(mapping["gateway"], cfg)
        else:
            gw = pick_gateway(None, cfg)
        if path == "/v1/chat/completions" and isinstance(body, dict):
            body["model"] = mapping.get("upstream_model") if mapping else (
                next((m["upstream_model"] for m in cfg["models"] if m.get("type") == "text"), body.get("model")))
        log(f"POST {path} model={model_id} gateway={gw.get('id') if gw else None}")
        code, result = call_upstream(gw, path, body if body else None)
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(result)))
        self.end_headers()
        self.wfile.write(result)

    def handle_image(self, path):
        if "multipart/form-data" in self.headers.get("Content-Type", ""):
            fields, files = parse_multipart(self)
            body = {}
            for k in ("prompt", "size", "model"):
                if fields.get(k):
                    body[k] = fields[k]
            if files:
                body["image"] = files
        else:
            length = int(self.headers.get("Content-Length", 0))
            try:
                body = json.loads(self.rfile.read(length) or b"{}")
            except Exception:
                body = {}
        cfg = load_config()
        mapping = find_model(body.get("model"), cfg) or next(
            (m for m in cfg["models"] if m.get("type") == "image"), None)
        upstream_path = mapping.get("path", "/v1/images/generations") if mapping else path
        gw = pick_gateway(mapping.get("gateway") if mapping else None, cfg)
        log(f"IMAGE model={body.get('model')} -> {mapping.get('upstream_model') if mapping else '?'} gw={gw.get('id') if gw else None}")
        agnes_body = transform_image(body, mapping or {}, cfg)
        code, raw = call_upstream(gw, upstream_path, agnes_body)
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def handle_video_submit(self):
        length = int(self.headers.get("Content-Length", 0))
        try:
            body = json.loads(self.rfile.read(length) or b"{}")
        except Exception:
            body = {}
        cfg = load_config()
        mapping = find_model(body.get("model"), cfg) if isinstance(body, dict) else None
        if not mapping or mapping.get("type") != "video":
            json_response(self, 400, {"error": {"message": "视频模型未配置，拒绝回退到其他模型"}})
            return
        if agnes_family(mapping["upstream_model"]) != "agnes_video":
            json_response(self, 400, {"error": {"message": "视频路由当前仅实现 Agnes 视频转换与轮询协议"}})
            return
        gw = pick_gateway(mapping["gateway"], cfg)
        upstream_path = mapping["path"]
        agnes_body = transform_video(body, mapping)
        log(f"VIDEO model={body.get('model')} -> {agnes_body.get('model')} gw={gw.get('id') if gw else None}")
        code, raw = call_upstream(gw, upstream_path, agnes_body)
        if code != 200:
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return
        try:
            data = json.loads(raw)
        except Exception:
            data = {}
        vid = (data.get("video_id") or data.get("id") or data.get("task_id")) if isinstance(data, dict) else None
        if not isinstance(vid, str) or not vid.strip():
            json_response(self, 502, {"error": {"message": "上游未返回有效 video_id"}})
            return
        try:
            remember_task(vid, gw, mapping["upstream_model"])
        except (OSError, ValueError):
            json_response(self, 502, {"error": {"message": "任务路由持久化失败或任务 ID 冲突，拒绝不安全轮询"}})
            return
        json_response(self, 200, {
            "id": vid, "task_id": vid, "video_id": vid, "object": "video", "status": "queued",
            "data": {"id": vid, "task_id": vid, "video_id": vid, "status": "queued"},
        })

    def handle_video_poll(self, vid):
        vid = urllib.parse.unquote(vid)
        try:
            route = task_route(vid)
            if route is None:
                json_response(self, 404, {"error": {"message": "未知视频任务，未找到持久路由；不会请求任何上游"}})
                return
            cfg = load_config()
            gw = next((g for g in cfg["gateways"] if g["id"] == route["gateway"]), None)
            if gw is None or gw["base_url"] != route["base_url"]:
                json_response(self, 409, {"error": {"message": "任务原网关已删除或地址已变更，拒绝转发到其他网关"}})
                return
            model_name = route["upstream_model"]
        except (OSError, ValueError, KeyError, TypeError):
            json_response(self, 503, {"error": {"message": "无法读取有效任务路由或配置；未请求上游"}})
            return
        query = urllib.parse.urlencode({"video_id": vid, "model_name": model_name})
        code, raw = call_upstream(gw, "/agnesapi?" + query, method="GET")
        if code != 200:
            json_response(self, code, {"data": {"status": "FAILURE", "error": raw.decode("utf-8", "ignore")[:300]}})
            return
        try:
            data = json.loads(raw)
        except Exception:
            json_response(self, 502, {"data": {"status": "FAILURE"}})
            return
        status = str(data.get("status", "")).lower()
        if status == "completed":
            url = (data.get("url") or data.get("video_url") or
                   (data.get("data") or {}).get("url"))
            out = {"status": "SUCCESS", "result_url": url, "progress": 100, "raw": data}
        elif status in ("failed", "cancelled", "canceled"):
            out = {"status": "FAILURE", "error": data.get("error"), "raw": data}
        else:
            out = {"status": "RUNNING", "progress": data.get("progress", 0)}
        json_response(self, 200, {"data": out, "id": vid, "status": status})


def main():
    cfg = load_config()
    port = int(cfg["port"])
    server = ThreadingHTTPServer(("127.0.0.1", port), BridgeHandler)
    log(f"模型桥接已启动: http://127.0.0.1:{port}")
    log(f"网关 {len(cfg['gateways'])} 个，模型映射 {len(cfg['models'])} 条，配置: {CONFIG_PATH}")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
