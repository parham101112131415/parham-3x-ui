package service

import (
	"errors"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/gorm"
)

// PlanService owns the reusable client-package templates (model.Plan).
// Applying a plan to a client lives in client_plan.go; this file is CRUD only.
type PlanService struct{}

func validatePlan(p *model.Plan) error {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return common.NewError("plan name is required")
	}
	if p.TotalGB < 0 {
		return common.NewError("plan totalGB must not be negative")
	}
	if p.DurationDays < 0 {
		return common.NewError("plan durationDays must not be negative")
	}
	if p.Price < 0 {
		return common.NewError("plan price must not be negative")
	}
	return nil
}

func (s *PlanService) ListPlans() ([]model.Plan, error) {
	plans := []model.Plan{}
	if err := database.GetDB().Order("id ASC").Find(&plans).Error; err != nil {
		return nil, err
	}
	return plans, nil
}

func (s *PlanService) GetPlan(id int) (*model.Plan, error) {
	if id <= 0 {
		return nil, common.NewError("plan id is required")
	}
	plan := &model.Plan{}
	if err := database.GetDB().First(plan, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, common.NewError("plan not found")
		}
		return nil, err
	}
	return plan, nil
}

func (s *PlanService) CreatePlan(plan *model.Plan) error {
	if err := validatePlan(plan); err != nil {
		return err
	}
	plan.Id = 0
	var taken int64
	if err := database.GetDB().Model(&model.Plan{}).Where("name = ?", plan.Name).Count(&taken).Error; err != nil {
		return err
	}
	if taken > 0 {
		return common.NewError("plan name already in use:", plan.Name)
	}
	return database.GetDB().Create(plan).Error
}

func (s *PlanService) UpdatePlan(id int, plan *model.Plan) error {
	if err := validatePlan(plan); err != nil {
		return err
	}
	if _, err := s.GetPlan(id); err != nil {
		return err
	}
	var taken int64
	if err := database.GetDB().Model(&model.Plan{}).
		Where("name = ? AND id <> ?", plan.Name, id).Count(&taken).Error; err != nil {
		return err
	}
	if taken > 0 {
		return common.NewError("plan name already in use:", plan.Name)
	}
	return database.GetDB().Model(&model.Plan{}).Where("id = ?", id).
		Updates(map[string]any{
			"name":          plan.Name,
			"total_gb":      plan.TotalGB,
			"duration_days": plan.DurationDays,
			"price":         plan.Price,
		}).Error
}

// DeletePlan removes only the template. Clients a plan was applied to keep
// the quota/expiry stamped on them; nothing references the plan row.
func (s *PlanService) DeletePlan(id int) error {
	if _, err := s.GetPlan(id); err != nil {
		return err
	}
	return database.GetDB().Delete(&model.Plan{}, id).Error
}
