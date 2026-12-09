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

package iamscope_test

import (
	"context"

	"github.com/TencentBlueKing/gopkg/stringx"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/bkintegrations/bkiam"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/common/config"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/common/testutil"
	bkmsapp "github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/app"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/workspace"
	"github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/core/workspace/iamscope"
	bscpcfgmodel "github.com/TencentBlueKing/blueking-service-governance/bkms-server/pkg/extension/bscpcfg/model"
)

var _ = Describe("Build", func() {
	var ctx context.Context
	var db *mongo.Database
	var ws workspace.Workspace

	BeforeEach(func() {
		ctx = testutil.NewDefaultTenantContext()
		db = testutil.NewDB(GinkgoT())

		origUseStub := config.G.Development.UseStubBkCMDB
		origDisableRepo := config.G.FeatureIntegrations.DisableIndependentBkRepo
		config.G.Development.UseStubBkCMDB = true
		config.G.FeatureIntegrations.DisableIndependentBkRepo = true
		DeferCleanup(func() {
			config.G.Development.UseStubBkCMDB = origUseStub
			config.G.FeatureIntegrations.DisableIndependentBkRepo = origDisableRepo
		})

		ws = workspace.Workspace{
			ID:          "ws-" + stringx.Random(6),
			DisplayName: "Demo Space",
			Creator:     "alice",
			BkSystems: workspace.BkSystems{
				BkCIProjectID:      "bkms-demo",
				BkBCSProjectID:     "bcs-uuid",
				BkRepoProjectID:    "repo-demo",
				BkMonitorProjectID: "-1001",
				BkLogProjectID:     "-1001",
			},
		}
	})

	It("should include all linked platforms with the same mapping as workspace creation", func() {
		data, err := iamscope.Build(ctx, db, ws)
		Expect(err).NotTo(HaveOccurred())

		Expect(data.WorkspaceID).To(Equal(ws.ID))
		Expect(data.WorkspaceName).To(Equal("Demo Space"))
		Expect(data.BKCI).To(Equal(&bkiam.BKCIOptions{ProjectID: "bkms-demo", ProjectName: "bkms-demo"}))
		Expect(data.BCS).To(Equal(&bkiam.BCSOptions{ProjectID: "bcs-uuid", ProjectName: "bkms-demo"}))
		Expect(data.BKRepo).To(Equal(&bkiam.BKRepoOptions{ProjectID: "repo-demo", ProjectName: "repo-demo"}))
		Expect(data.BKMonitor).To(Equal(&bkiam.BKMonitorOptions{SpaceID: "-1001", SpaceName: "Demo Space"}))
		Expect(data.BKLog).To(Equal(&bkiam.BKLogOptions{SpaceID: "-1001", SpaceName: "Demo Space"}))
		Expect(data.BSCP).To(BeNil())
	})

	It("should omit bkrepo when the independent bkrepo is deployed", func() {
		config.G.FeatureIntegrations.DisableIndependentBkRepo = false

		data, err := iamscope.Build(ctx, db, ws)
		Expect(err).NotTo(HaveOccurred())
		Expect(data.BKRepo).To(BeNil())
		Expect(data.BKCI).NotTo(BeNil())
	})

	It("should omit platforms that are not linked yet", func() {
		ws.BkSystems.BkMonitorProjectID = ""
		ws.BkSystems.BkLogProjectID = ""

		data, err := iamscope.Build(ctx, db, ws)
		Expect(err).NotTo(HaveOccurred())
		Expect(data.BKMonitor).To(BeNil())
		Expect(data.BKLog).To(BeNil())
		Expect(data.BKCI).NotTo(BeNil())
		Expect(data.BCS).NotTo(BeNil())
	})

	Context("when the workspace is bound to bscp", func() {
		var appStore *bkmsapp.ApplicationStore
		var bindingStore *bscpcfgmodel.EnvBindingStore
		var appIDs []string

		createBinding := func(appID, envName, bscpAppID string) {
			Expect(bindingStore.Create(ctx, &bscpcfgmodel.EnvBinding{
				AppID:       appID,
				EnvName:     envName,
				BscpEnvID:   "1",
				BscpEnvName: envName,
				BscpAppID:   bscpAppID,
				Operator:    "tester",
			})).To(Succeed())
		}

		BeforeEach(func() {
			ws.BkSystems.BkCCBizID = "100001"
			ws.BkSystems.BkBSCPProjectID = "12"

			appStore = testutil.NewStore(GinkgoT(), bkmsapp.AppMeta)
			bindingStore = testutil.NewStore(GinkgoT(), bscpcfgmodel.EnvBindingMeta)
			appIDs = []string{"app-a-" + stringx.Random(6), "app-b-" + stringx.Random(6)}
			for _, id := range appIDs {
				Expect(appStore.Create(ctx, &bkmsapp.Application{
					ID: id, WorkspaceID: ws.ID, Name: id, DisplayName: id,
				})).To(Succeed())
			}
			DeferCleanup(func() {
				for _, id := range appIDs {
					_, _ = bindingStore.DeleteMany(ctx, bscpcfgmodel.ByApp(id))
					_, _ = appStore.DeleteMany(ctx, bkmsapp.ByID(id))
				}
			})
		})

		It("should include each bound bscp app once", func() {
			createBinding(appIDs[0], "dev", "541")
			createBinding(appIDs[0], "prod", "541")
			createBinding(appIDs[1], "dev", "542")

			data, err := iamscope.Build(ctx, db, ws)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.BSCP).NotTo(BeNil())
			Expect(data.BSCP.BizID).To(Equal("100001"))
			Expect(data.BSCP.BizName).To(Equal("stub-biz-a"))
			Expect(data.BSCP.Services).To(ConsistOf(
				bkiam.BSCPService{ID: "541", Name: appIDs[0]},
				bkiam.BSCPService{ID: "542", Name: appIDs[1]},
			))
		})

		It("should return nil bscp options when no app is bound", func() {
			data, err := iamscope.Build(ctx, db, ws)
			Expect(err).NotTo(HaveOccurred())
			Expect(data.BSCP).To(BeNil())
		})
	})
})
