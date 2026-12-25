package trader

import (
	"context"
	"errors"
	"fmt"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
)

// optional capabilities are bound at construction. The dynamic lookup supports
// direct AutoTrader construction in focused tests while keeping one central point.
func (at *AutoTrader) protectionCapability() tradingdomain.ProtectionManager {
	if at.protection != nil {
		return at.protection
	}
	if at.execution == nil {
		return nil
	}
	manager, _ := at.execution.(tradingdomain.ProtectionManager)
	return manager
}

func (at *AutoTrader) openMarginCapability() tradingdomain.OpenMarginReviewer {
	if at.marginReviewer != nil {
		return at.marginReviewer
	}
	if at.execution == nil {
		return nil
	}
	reviewer, _ := at.execution.(tradingdomain.OpenMarginReviewer)
	return reviewer
}

// configureContract uses one coherent settings operation when the venue can
// apply leverage and margin mode together. A leverage-only adapter reports the
// unsupported margin-mode setting instead of returning silent success.
func (at *AutoTrader) configureContract(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	writer := at.settingsWriter
	if writer == nil {
		writer, _ = at.execution.(tradingdomain.ContractSettingsWriter)
	}
	if writer != nil {
		return writer.ApplyContractSettings(ctx, instrument, settings)
	}
	configurer := at.leverageConfigurator
	if configurer == nil {
		configurer, _ = at.execution.(tradingdomain.LeverageConfigurator)
	}
	if configurer != nil {
		var errs []error
		if settings.Leverage > 0 {
			if err := configurer.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
				errs = append(errs, tradingdomain.CapabilityUnavailable(at.exchange, tradingdomain.CapabilityLeverageSettings, "leverage update failed", err))
			}
		}
		if settings.MarginMode != "" {
			errs = append(errs, tradingdomain.UnsupportedCapability(at.exchange, tradingdomain.CapabilityContractSettings, "venue adapter cannot change margin mode; configure it at the venue"))
		}
		return errors.Join(errs...)
	}
	return tradingdomain.UnsupportedCapability(at.exchange, tradingdomain.CapabilityContractSettings, "venue has no contract settings capability")
}

func (at *AutoTrader) configureContractBestEffort(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) {
	if err := at.configureContract(ctx, instrument, settings); err != nil {
		if errors.Is(err, tradingdomain.ErrUnsupportedCapability) {
			logger.Warnf("⚠️ [能力限制] %s：%v", instrument.Symbol, err)
			return
		}
		logger.Warnf("⚠️ [合约设置] %s：%v", instrument.Symbol, err)
	}
}

func unsupportedManagedCapability(venue string, capability tradingdomain.Capability, detail string) error {
	return fmt.Errorf("managed trading unavailable: %w", tradingdomain.UnsupportedCapability(venue, capability, detail))
}
