# 内网正式部署

2026-11-19 使用更新后的前端重新部署，发布标识为 `20261119-r2`。服务器为 `192.168.19.9`，部署目录为 `/data/deployments/lens-qs`，Compose 项目名为 `lens-qs`。

## 入口与发布来源

- 页面及同源 API：`http://192.168.19.9:9012`。
- 前端部署源为 `C:\Users\laotopdongwei\Downloads\data summary`。本次发布通过 `npm run build` 构建并执行 TypeScript 检查。
- 后端来源：提交 `16e9234903f921303544b65d5c8b1679ab1df3b5`，重新构建 Linux amd64 静态程序。
- 前端源码摘要：`f86c561b86890e5ce9c9958be31276932e3087c396852a2919d67bdb4f857c33`。逐文件源码和发布产物 SHA-256 保存在服务器 `manifest.json`。

**本机前端源码只作为部署源，不能认为是开发基线。** 上述本机目录用于发布构建。后端开发以本仓库的代码、数据库迁移和 API 契约为准。

## 数据与配置

2026-11-19 发布记录中的正式数据库为 PostgreSQL 16，库名 `lensqs`，结构版本 `0011`，持久化目录为 `data/postgres`。当时重新初始化空业务库，包含配置管理员、13 道工序、基础字典和 18 条参考部件号。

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

## 0014 切换准备

以下步骤记录 `0014` 阶段的切换方案。该阶段的维护程序和 API 可从提交 `3a7e181` 构建。

1. 使用维护工具的 `-status` 盘点正式库实际结构、数据摘要和目标指纹。停写后以匹配 PostgreSQL 版本的工具做一致备份，在独立库恢复并核对摘要，生成验证回执。
2. 使用 `0014` 维护程序对经核对的目标执行 `-upgrade -target-fingerprint <fingerprint> -verified-backup <receipt>`。迁移从升级前的工序目录固化存量正常路线。将量测目录随同版 API 发布，迁移完成后再启动并加载目录。
3. 核对健康检查、工序目录、字段结构 `4` 和模板 `general-3`。协调前端调用方消费只读批次号、人员候选及组详情中的 `completion`。切换步骤和阶段验收分别记录。[后端维护](../backend/README.md) · [填报更新验收](inspection-entry-and-measurement-plan.md)

## 0015 订单批次接入

本阶段的后端和 HTTP 验收使用独立空库。使用 `0015` 维护程序执行 `-initialize`，再装载工序和样品目录。启动后的 `/healthz` 校验服务就绪，维护工具 `-status` 核对结构为 `0015`。含原生产批、检验单或领域事件的旧库会被维护程序拒绝升级。

正式接入前需核对在用数据库的结构和业务数据，确认旧数据的保留与追溯方式，并协调前端采用订单批次接口。

前端提交表单总数后，调用该表单下的订单批次登记接口。填报候选切换到 `GET /api/v2/order-batches`，建组传入候选中的订单批次 ID。报表分别传入表单登记 ID 和订单批次 ID。 [接口契约](api.md#6-表单订单批次与工序组)

## 0016 人员候选与当前进度

已有 `0015` 数据库使用显式升级流程，空库可直接装配至 `0016`。原共享人员候选归入正常检验。前端按账户类型读取本类型人员名单，以文本展示订单批次候选号，并在需要进度的表单或批次列表传入 `include_status=true`。 [升级流程](../backend/README.md#只读盘点备份及受控重建) [当前检验进度](api.md#64-当前检验进度)

## 0017 登记归档

现有 `0016` 数据库使用显式升级流程添加归档时点，现有登记初始为未归档。空库直接装配到 `0017`。 [升级流程](../backend/README.md#只读盘点备份及受控重建) [归档接口](api.md#表单与订单批次归档)

## 验证结果

已校验服务器发布产物与清单一致，三个容器健康，正式库结构及空业务状态符合预期。已通过实际浏览器验证管理员登录、数据报表、质量录入、筛选汇总、表单追溯、用户管理和退出；最终直连检查无页面脚本或 HTTP 错误。结果保存在服务器 `browser-verification.json`。
