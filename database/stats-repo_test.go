//nolint:all
package database

import (
	"testing"

	"github.com/Warp-net/warpnet/database/local-store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
)

type StatsRepoTestSuite struct {
	suite.Suite

	db *local_store.DB
}

func (s *StatsRepoTestSuite) SetupSuite() {
	s.db = newTestDB(s.T())
}

func (s *StatsRepoTestSuite) TestNewStatsRepo() {
	repo := NewStatsRepo(s.db)
	assert.NotNil(s.T(), repo)
}

func TestStatsRepoTestSuite(t *testing.T) {
	suite.Run(t, new(StatsRepoTestSuite))
}
