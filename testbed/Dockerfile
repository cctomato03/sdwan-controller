FROM ubuntu:22.04

ENV DEBIAN_FRONTEND=noninteractive
ENV TZ=Asia/Shanghai
RUN sed -i 's/archive.ubuntu.com/mirrors.tuna.tsinghua.edu.cn/g; s/security.ubuntu.com/mirrors.tuna.tsinghua.edu.cn/g' /etc/apt/sources.list 2>/dev/null || true

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    iproute2 \
    iputils-ping \
    curl \
    python3 \
    tzdata \
    util-linux \
    netplan.io \
    net-tools \
    tcpdump \
    traceroute \
    && rm -rf /var/lib/apt/lists/*

RUN mkdir -p /app/configs /app/data /var/lib/sdwan/state /opt/nebula /app/logs

COPY artifacts/sdwan-controller /app/sdwan-controller
COPY artifacts/sdwan-agent /app/sdwan-agent
COPY artifacts/nebula /opt/nebula/nebula
RUN chmod +x /app/sdwan-controller /app/sdwan-agent /opt/nebula/nebula
# 管理通道 mTLS（指标 12）
EXPOSE 8443

COPY controller-config.yaml /app/configs/controller.yaml
COPY agent-config.yaml /app/configs/agent.yaml

WORKDIR /app

# 前端静态资源（可选）：存在时控制器直接在同一端口托管 Web 界面，验收只需访问 http://<controller>:8090/
COPY artifacts/web-dist /app/web/dist
ENV WEB_DIST_DIR=/app/web/dist

# 节点安装包（Agent + Nebula + 安装脚本），由 build-artifacts.sh 从数据面仓库导出
RUN cp /opt/nebula/nebula /app/nebula
COPY artifacts/agent-install /app/agent-install
