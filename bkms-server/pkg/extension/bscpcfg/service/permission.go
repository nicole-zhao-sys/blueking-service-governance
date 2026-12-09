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

package service

import (
	"context"

	"github.com/pkg/errors"
	"github.com/samber/lo"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/bkintegrations/bkiam"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/workspace"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/workspace/iamscope"
	bscpapi "github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/infras/cloudapi/bscp"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/infras/perm"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/observability/metrics"
)

// addBSCPPermissions 将 BSCP App 加入 workspace 的权限范围
//
// 分级管理员是覆盖写入，因此按本地数据重建所有平台的授权范围，并带上本次的 BSCP App（其绑定记录尚未写入）。
//
// 读取的模型：app、bscpcfg env binding。
func addBSCPPermissions(
	ctx context.Context,
	db *mongo.Database,
	ws *workspace.Workspace,
	bscpApp *bscpapi.App,
) (err error) {
	defer func() {
		if err != nil {
			metrics.BscpcfgStepFailed("refresh_permissions")
		}
	}()

	workspaceData, err := iamscope.Build(ctx, db, *ws)
	if err != nil {
		return errors.Wrapf(err, "build iam data of workspace %s", ws.ID)
	}
	if workspaceData.BSCP == nil {
		workspaceData.BSCP = &bkiam.BSCPOptions{
			BizID:   ws.BkSystems.BkCCBizID,
			BizName: iamscope.BizName(ctx, *ws),
		}
	}
	workspaceData.BSCP.Services = withBSCPService(workspaceData.BSCP.Services, bscpApp)

	// 新增管理员权限范围
	permMgr := perm.NewManager()
	if err = permMgr.UpdateWorkspaceAdmin(ctx, workspaceData); err != nil {
		return errors.Wrap(err, "update workspace admin")
	}

	// 新增内置角色权限范围（sre、developer、operator）
	if err = permMgr.UpdateWorkspaceScopeBuiltinRoles(ctx, workspaceData); err != nil {
		return errors.Wrap(err, "update workspace scope builtin roles")
	}

	return nil
}

// withBSCPService 返回加入 bscpApp 后的服务列表，已存在时原样返回
func withBSCPService(services []bkiam.BSCPService, bscpApp *bscpapi.App) []bkiam.BSCPService {
	if lo.ContainsBy(services, func(svc bkiam.BSCPService) bool { return svc.ID == bscpApp.ID }) {
		return services
	}
	return append(services, bkiam.BSCPService{ID: bscpApp.ID, Name: bscpApp.Name})
}
