#!/bin/sh
# ARTEX 守护启动脚本（Linux / macOS / Docker ENTRYPOINT）
#
# 用法：
#   ./start.sh                       前台运行（Ctrl-C 停止）
#   nohup ./start.sh >artex.log 2>&1 &   后台常驻
#   ./start.sh -addr :9000           额外参数原样透传给 artex
#
# 按显式部署环境初始化持久化路径、主机映射和 CA，再启动 artex。
# 进程退出后按退出码决定要不要再拉起；普通本地启动无需设置这些环境变量。
#
#   0      用户正常停止        → 退出循环
#   75     程序请求重启        → 立刻重跑（页面点了"一键更新"或"回滚"）
#   其他   崩溃                → 退避后重跑（1→2→4…最多 60 秒）
#
# 刻意不在这里做下载、SHA256 校验或换装：那些逻辑在 sh 和 bat 上要写两套，
# 而它们恰恰是最不能出错的一环——一旦换上跑不起来的二进制，本脚本会忠实地
# 反复拉起它，用户只能上机器手工救。所以校验/换装全部留在 Go 里（selfupdate 包），
# 由 artex 自己在启动时完成，脚本保持傻瓜化。
set -eu

cd "$(dirname "$0")" || exit 1

BIN=./artex
[ -x "$BIN" ] || { echo "[artex] 找不到可执行文件 $BIN" >&2; exit 1; }

RESTART_CODE=75
MAX_DELAY=60

child=0
stopping=0

# 转发停止信号给 artex 本体。
#
# Docker 下这是必需的：docker stop 只把 SIGTERM 发给 PID 1（也就是本脚本），
# 不会发给子进程。不转发的话 artex 收不到信号、做不了优雅关闭，10 秒后被 SIGKILL
# 硬杀，正在跑的任务直接断在半路。
forward() {
	stopping=1
	if [ "$child" -ne 0 ]; then
		kill -TERM "$child" 2>/dev/null || true
	else
		# 初始化等待或崩溃退避期间尚无 Agent 子进程，直接响应停止。
		exit 0
	fi
}
trap forward INT TERM

# 平台部署先创建数据卷，再导入迁移数据；就绪文件出现前不连接业务数据库。
if [ -n "${ARTEX_WAIT_FOR_FILE:-}" ]; then
    while [ ! -f "$ARTEX_WAIT_FOR_FILE" ]; do
        sleep 1
    done
fi

# Runner 暂未提供 extra_hosts 参数。通过部署环境显式传入别名，重启时重新应用。
# 格式：{"host-relay":"192.168.240.1","host.docker.internal":"192.168.240.1"}
if [ -n "${ARTEX_EXTRA_HOSTS:-}" ]; then
    python3 - <<'PY'
import ipaddress
import json
import os
import re
from pathlib import Path

aliases = json.loads(os.environ["ARTEX_EXTRA_HOSTS"])
if not isinstance(aliases, dict):
    raise ValueError("ARTEX_EXTRA_HOSTS must be an object")
entries = []
for name, address in aliases.items():
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9.-]*", name):
        raise ValueError("invalid host alias")
    entries.append(f"{ipaddress.ip_address(address)}\t{name}\t# artex-extra-hosts")
hosts = Path("/etc/hosts")
lines = [line for line in hosts.read_text().splitlines() if not line.endswith("# artex-extra-hosts")]
# /etc/hosts 是 Docker 挂载文件，保留 inode，不能使用 rename 替换。
hosts.write_text("\n".join(lines + entries) + "\n")
PY
fi

# 一个命名卷同时保存工作数据和私有配置；仅 data 子目录作为可浏览工作区。
# 保留 /app/data，兼容历史任务保存的绝对路径。
if [ -n "${ARTEX_DATA_DIR:-}" ] && [ "$ARTEX_DATA_DIR" != /app/data ]; then
    case "$ARTEX_DATA_DIR" in
        /app/data/*) echo 'ARTEX_DATA_DIR cannot be inside /app/data' >&2; exit 1 ;;
        /*) ;;
        *) echo 'ARTEX_DATA_DIR must be an absolute path' >&2; exit 1 ;;
    esac
    mkdir -p "$ARTEX_DATA_DIR"
    if [ -d /app/data ] && [ ! -L /app/data ]; then
        rmdir /app/data
    fi
    ln -sfn "$ARTEX_DATA_DIR" /app/data
fi

# JWT 签名密钥保存在工作区之外，迁移后保留原登录会话。
if [ -n "${ARTEX_JWT_KEY_FILE:-}" ] && [ "$ARTEX_JWT_KEY_FILE" != /app/jwt.key ]; then
    case "$ARTEX_JWT_KEY_FILE" in
        /*) ;;
        *) echo 'ARTEX_JWT_KEY_FILE must be an absolute path' >&2; exit 1 ;;
    esac
    mkdir -p "$(dirname "$ARTEX_JWT_KEY_FILE")"
    ln -sfn "$ARTEX_JWT_KEY_FILE" /app/jwt.key
fi

# 保持历史任务中的 /app/skills 路径可用，实际内容由平台命名卷持久化。
if [ -n "${ARTEX_SKILL_DIR:-}" ] && [ "$ARTEX_SKILL_DIR" != /app/skills ]; then
    case "$ARTEX_SKILL_DIR" in
        /app/skills/*) echo 'ARTEX_SKILL_DIR cannot be inside /app/skills' >&2; exit 1 ;;
        /*) ;;
        *) echo 'ARTEX_SKILL_DIR must be an absolute path' >&2; exit 1 ;;
    esac
    mkdir -p "$ARTEX_SKILL_DIR"
    if [ -d /app/skills ] && [ ! -L /app/skills ]; then
        mv /app/skills /app/builtin-skills
    fi
    ln -sfn "$ARTEX_SKILL_DIR" /app/skills
fi

# 仅导入显式指定目录中的公开 CA，保留系统根证书并支持移除旧的自定义 CA。
if [ -n "${ARTEX_CA_DIR:-}" ]; then
    [ -d "$ARTEX_CA_DIR" ] || { echo 'ARTEX_CA_DIR does not exist' >&2; exit 1; }
    trust_dir=/usr/local/share/ca-certificates/artex-runtime
    mkdir -p "$trust_dir"
    rm -f "$trust_dir"/*.crt
    for cert in "$ARTEX_CA_DIR"/*.crt; do
        [ -f "$cert" ] || continue
        openssl x509 -in "$cert" -noout
        cp "$cert" "$trust_dir/"
    done
    update-ca-certificates --fresh
fi

# 初始化失败立即退出；守护循环需要读取非零退出码，再决定重启或退避。
set +e

delay=1
while :; do
	"$BIN" "$@" &
	child=$!

	# 信号会打断 wait 并让它返回 >128。此时子进程其实还在做优雅关闭，
	# 必须再 wait 一次才能拿到它真正的退出码。
	wait "$child"
	code=$?
	if [ "$code" -gt 128 ]; then
		wait "$child"
		code=$?
	fi
	child=0

	if [ "$stopping" -eq 1 ]; then
		echo "[artex] 已停止"
		exit 0
	fi

	case "$code" in
		0)
			echo "[artex] 正常退出"
			exit 0
			;;
		"$RESTART_CODE")
			# 更新/回滚已就绪：重跑后 artex 会在启动时完成换装（见 selfupdate.Bootstrap）。
			echo "[artex] 请求重启（应用新版本）…"
			delay=1
			;;
		*)
			echo "[artex] 异常退出 (code=$code)，${delay}s 后重启" >&2
			sleep "$delay"
			delay=$((delay * 2))
			[ "$delay" -gt "$MAX_DELAY" ] && delay=$MAX_DELAY
			;;
	esac
done
