/*
 * TencentBlueKing is pleased to support the open source community by making
 * 蓝鲸智云 - 混合云管理平台 (BlueKing - Hybrid Cloud Management System) available.
 * Copyright (C) 2022 THL A29 Limited,
 * a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on
 * an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 *
 * We undertake not to change the open source license (MIT license) applicable
 *
 * to the current version of the project delivered to anyone in the future.
 */

package daoplugin

import (
	"testing"

	"hcm/pkg/criteria/errf"
	tableplugin "hcm/pkg/dal/table/plugin"
	"hcm/pkg/kit"
	"hcm/pkg/runtime/filter"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmptyFilterExprRejected(t *testing.T) {
	kt := kit.New()
	emptyExprs := []*filter.Expression{
		nil,
		{},
		{Op: filter.And, Rules: []filter.RuleFactory{}},
	}

	pluginDao := &Dao{}
	instanceDao := &IacPluginInstanceDao{}
	schemaDao := &IacPluginSchemaDao{}

	for _, expr := range emptyExprs {
		_, err := pluginDao.UpdateWithTx(kt, nil, expr, &tableplugin.IaCPluginTable{})
		require.Error(t, err)
		assert.Equal(t, errf.InvalidParameter, errf.Error(err).Code)

		err = pluginDao.DeleteWithTx(kt, nil, expr)
		require.Error(t, err)
		assert.Equal(t, errf.InvalidParameter, errf.Error(err).Code)

		err = instanceDao.UpdateWithTx(kt, nil, expr, &tableplugin.IacPluginInstanceTable{})
		require.Error(t, err)
		assert.Equal(t, errf.InvalidParameter, errf.Error(err).Code)

		err = instanceDao.DeleteWithTx(kt, nil, expr)
		require.Error(t, err)
		assert.Equal(t, errf.InvalidParameter, errf.Error(err).Code)

		err = schemaDao.UpdateWithTx(kt, nil, expr, &tableplugin.IacPluginSchemaTable{})
		require.Error(t, err)
		assert.Equal(t, errf.InvalidParameter, errf.Error(err).Code)

		err = schemaDao.DeleteWithTx(kt, nil, expr)
		require.Error(t, err)
		assert.Equal(t, errf.InvalidParameter, errf.Error(err).Code)
	}
}
