# 内网正式部署

2026-11-19 使用更新后的前端重新部署，发布标识为 `20261119-r2`。服务器为 `192.168.19.9`，部署目录为 `/data/deployments/lens-qs`，Compose 项目名为 `lens-qs`。

## 入口与发布来源

- 页面及同源 API：`http://192.168.19.9:9012`。
- 前端来源：`C:\Users\laotopdongwei\Downloads\data summary`，已重新执行 `npm run build`，包含 TypeScript 检查。
- 后端来源：提交 `16e9234903f921303544b65d5c8b1679ab1df3b5`，重新构建 Linux amd64 静态程序。
- 前端源码摘要：`f86c561b86890e5ce9c9958be31276932e3087c396852a2919d67bdb4f857c33`。逐文件源码和发布产物 SHA-256 保存在服务器 `manifest.json`。

## 数据与配置

正式数据库为 PostgreSQL 16，库名 `lensqs`，结构版本 `0011`，持久化目录为 `data/postgres`。本次重新初始化空业务库，包含配置管理员、13 道工序、基础字典和 18 条参考部件号，生产批、工序组及检验记录为零。

管理员登录名为 `admin`，密码使用项目 `BOOTSTRAP_ADMIN_*` 配置。服务器 `.env` 保存 Compose 参数，`app.env` 保存应用配置，两者权限为 `0600`，不得提交 Git。API 发布目录只读挂载，不挂载本机 SQLite 数据。

Nginx、API 和 PostgreSQL 分别使用独立容器，只有 Web 入口绑定 `192.168.19.9:9012`，API 和数据库不发布主机端口。容器设置 `restart: unless-stopped`。

## 备份

初始 PostgreSQL 备份位于 `backups/initial-20261119-r2/lensqs.dump`，使用同版本 `pg_dump --format=custom` 生成，已用 `pg_restore --exit-on-error` 恢复到隔离数据库并验证数据摘要。验证回执、状态和 SHA-256 位于同一目录，隔离恢复库已移除。

备份包为服务器 `backups/initial-20261119-r2.tar.gz`，异机副本位于 `D:\Pr\lens-qs\backend\backups\deployment-20261119-r2`，已核对 SHA-256。备份包含账号资料，不提交 Git。

## 运维

```sh
cd /data/deployments/lens-qs
docker compose config --quiet
docker compose up -d --wait
docker compose ps
docker compose logs --tail 100 api web db
curl -fsS http://192.168.19.9:9012/healthz
docker compose run --rm --no-deps --entrypoint /app/migrate api -status
```

普通启动只检查结构，不迁移或清库。发布文件位于 `release`，包括 API、维护工具、CSV 和前端 `dist`。后续更新前须停写并生成当前一致备份，核对新程序与数据库结构是否兼容；已有业务数据时，不能用本次初始备份直接覆盖当前库，也不要删除 `data/postgres`。

## 验证结果

已校验服务器发布产物与清单一致，三个容器健康，正式库结构及空业务状态符合预期。已通过实际浏览器验证管理员登录、数据报表、质量录入、筛选汇总、表单追溯、用户管理和退出；最终直连检查无页面脚本或 HTTP 错误。结果保存在服务器 `browser-verification.json`。
