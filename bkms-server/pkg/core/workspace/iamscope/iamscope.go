/*
 * TencentBlueKing is pleased to support the open source community by making
 * 蓝鲸智云 - 服务治理 (BlueKing Service Governance) available.
 * Copyright (C) Tencent. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 *
 *  http://opensource.org/licenses/MIT
 *
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 *
 * We undertake not to change the open source license (MIT license) applicable
 * to the current version of the project delivered to anyone in the future.
 */

// Package iamscope 根据 workspace 已关联的平台资源生成权限中心授权数据。
//
// 分级管理员的授权范围是覆盖写入（PUT），更新时未带上的平台会被移出授权范围，
// 之后再给该平台授权会因超出分级管理员范围而失败，因此更新分级管理员前必须用 Build 生成完整数据。
package iamscope

import (
	"context"

	"github.com/pkg/errors"
	"github.com/samber/lo"
	"github.com/spf13/cast"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/bkintegrations/bkiam"
	log "github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/common/logging"
	bkmsapp "github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/app"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/workspace"
	bscpcfgmodel "github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/extension/bscpcfg/model"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/infras/account/auth"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/infras/cloudapi/bkcc"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/infras/perm"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/store"
)

// Build 生成 workspace 所有已关联平台的授权数据，未关联的平台不出现在结果中。
//
// 字段映射与创建分级管理员时保持一致：BCS.ProjectName 取 BkCIProjectID；制品库是否授权由 perm.BKRepoOptions 决定；
// 监控、日志平台的空间名称取 workspace 展示名。
//
// 读取的模型：app、bscpcfg env binding。
func Build(ctx context.Context, db *mongo.Database, ws workspace.Workspace) (bkiam.WorkspaceData, error) {
	sys := ws.BkSystems
	data := bkiam.WorkspaceData{
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.DisplayName,
	}
	if sys.BkCIProjectID != "" {
		data.BKCI = &bkiam.BKCIOptions{ProjectID: sys.BkCIProjectID, ProjectName: sys.BkCIProjectID}
	}
	if sys.BkBCSProjectID != "" {
		data.BCS = &bkiam.BCSOptions{ProjectID: sys.BkBCSProjectID, ProjectName: sys.BkCIProjectID}
	}
	if sys.BkRepoProjectID != "" {
		data.BKRepo = perm.BKRepoOptions(sys.BkRepoProjectID)
	}
	if sys.BkMonitorProjectID != "" {
		data.BKMonitor = &bkiam.BKMonitorOptions{SpaceID: sys.BkMonitorProjectID, SpaceName: ws.DisplayName}
	}
	if sys.BkLogProjectID != "" {
		data.BKLog = &bkiam.BKLogOptions{SpaceID: sys.BkLogProjectID, SpaceName: ws.DisplayName}
	}

	bscp, err := BSCPOptions(ctx, db, ws)
	if err != nil {
		return bkiam.WorkspaceData{}, err
	}
	data.BSCP = bscp
	return data, nil
}

// BSCPOptions 根据 workspace 下应用的 BSCP 环境绑定重建 BSCP 授权范围，未接入 BSCP 或没有绑定记录时返回 nil。
//
// BSCP App 的 IAM 资源 ID 为绑定记录中的 bscpAppID，名称为 bkms 应用 ID。
//
// 读取的模型：app、bscpcfg env binding。
func BSCPOptions(ctx context.Context, db *mongo.Database, ws workspace.Workspace) (*bkiam.BSCPOptions, error) {
	if ws.BkSystems.BkCCBizID == "" || ws.BkSystems.BkBSCPProjectID == "" {
		return nil, nil
	}

	apps, err := store.Of(db, bkmsapp.AppMeta).List(ctx, bkmsapp.InWorkspace(ws.ID))
	if err != nil {
		return nil, errors.Wrapf(err, "list apps of workspace %s", ws.ID)
	}
	appIDs := lo.Map(apps, func(app bkmsapp.Application, _ int) string { return app.ID })
	if len(appIDs) == 0 {
		return nil, nil
	}
	bindings, err := store.Of(db, bscpcfgmodel.EnvBindingMeta).
		List(ctx, store.Where("appID", bson.M{"$in": appIDs}))
	if err != nil {
		return nil, errors.Wrapf(err, "list bscp env bindings of workspace %s", ws.ID)
	}
	if len(bindings) == 0 {
		return nil, nil
	}

	services := lo.UniqBy(
		lo.Map(bindings, func(b bscpcfgmodel.EnvBinding, _ int) bkiam.BSCPService {
			return bkiam.BSCPService{ID: b.BscpAppID, Name: b.AppID}
		}),
		func(svc bkiam.BSCPService) string { return svc.ID },
	)
	return &bkiam.BSCPOptions{
		BizID:    ws.BkSystems.BkCCBizID,
		BizName:  BizName(ctx, ws),
		Services: services,
	}, nil
}

// BizName 查询 workspace 所属业务的名称；名称仅用于权限中心展示，查询失败时退化为业务 ID
func BizName(ctx context.Context, ws workspace.Workspace) string {
	bizID := ws.BkSystems.BkCCBizID
	client, err := bkcc.New(auth.User{ID: ws.Creator})
	if err != nil {
		log.Warnf(ctx, "workspace %s init bkcc client failed, use biz id as name: %v", ws.ID, err)
		return bizID
	}
	business, err := client.GetBusinessByID(ctx, cast.ToInt64(bizID))
	if err != nil {
		log.Warnf(ctx, "workspace %s get business %s failed, use biz id as name: %v", ws.ID, bizID, err)
		return bizID
	}
	return business.BizName
}
