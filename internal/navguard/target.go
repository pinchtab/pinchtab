package navguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/pinchtab/pinchtab/internal/netguard"
	"github.com/pinchtab/pinchtab/internal/security"
)

var (
	ErrHostUnresolved        = errors.New("could not resolve navigation host")
	ErrTargetInternalBlocked = errors.New("navigation target resolves to blocked private/internal IP")
)

// ValidateTarget resolves a navigation URL's target host and enforces SSRF
// protections using the Validator's TrustedResolveCIDRs. IDPI domain
// allowlisting happens upstream: callers compute allowExplicitInternal from
// the IDPI allowlist (handlers derive it via idpi Guard.DomainAllowed) and it
// overrides the private-IP block for explicitly allowed domains.
func (v *Validator) ValidateTarget(ctx context.Context, raw string, allowExplicitInternal bool) (*ValidatedTarget, error) {
	return ValidateTarget(ctx, raw, allowExplicitInternal, v.TrustedResolveCIDRs)
}

// ValidateTarget is the standalone target validator usable without a Validator instance.
func ValidateTarget(ctx context.Context, raw string, allowExplicitInternal bool, trustedResolveCIDRs []*net.IPNet) (*ValidatedTarget, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "about:blank") {
		return &ValidatedTarget{AllowInternal: true}, nil
	}

	// One extractor answers this for the whole process: the host the allowlist
	// matched upstream (allowExplicitInternal) and the host resolved and
	// SSRF-checked here must be the same string, or the override silently misses
	// exactly the single-label intranet names it exists for.
	host := security.ExtractHost(raw)
	if host == "" {
		// "Cannot check" must not share an outcome with "checked and safe". This
		// branch used to return success: no resolution, no private-IP check. Go and
		// the browser disagree about where an authority begins, so a target the
		// browser resolves and this cannot read was permitted unchecked — which is
		// how every slash-and-backslash spelling of a private address got past the
		// SSRF guard the correctly-spelled one is refused by.
		//
		// urls.EnsureScheme now collapses those spellings, so the browser's host and
		// this one agree and nothing reaches here that the browser would navigate.
		// The refusal is what keeps that a closed class rather than a claim about
		// how exactly this mirrors the WHATWG state machine: anything left with no
		// readable host is refused whether or not the normaliser anticipated it.
		//
		// The scheme check runs first so an unsafe scheme is still named as one.
		if err := ValidateURL(raw); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("navigation target has no readable host")
	}
	if netguard.IsLocalHost(host) {
		return &ValidatedTarget{AllowInternal: true}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	ips, err := ResolveHostAddrs(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("%w %q", ErrHostUnresolved, host)
	}
	if err := validateResolvedPublicIPs(ips); err != nil {
		if errors.Is(err, netguard.ErrPrivateInternalIP) {
			if allowExplicitInternal {
				return &ValidatedTarget{TrustedResolvedIP: ips}, nil
			}
			if len(trustedResolveCIDRs) > 0 && validateResolvedIPsWithTrustedCIDRs(ips, trustedResolveCIDRs) == nil {
				cidrs := make([]string, len(trustedResolveCIDRs))
				for i, c := range trustedResolveCIDRs {
					cidrs[i] = c.String()
				}
				addrs := make([]string, len(ips))
				for i, a := range ips {
					addrs[i] = a.String()
				}
				slog.Info("navigate: trusted resolve CIDR override",
					"host", host,
					"resolvedIPs", addrs,
					"trustedCIDRs", cidrs,
				)
				return &ValidatedTarget{TrustedResolvedIP: ips}, nil
			}
			return nil, fmt.Errorf("%w (host %q)", ErrTargetInternalBlocked, host)
		}
		return nil, fmt.Errorf("%w %q", ErrHostUnresolved, host)
	}
	return &ValidatedTarget{}, nil
}

func validateResolvedPublicIPs(ips []netip.Addr) error {
	_, err := netguard.ValidateResolvedPublicAddrs(ips)
	return err
}

func validateResolvedIPsWithTrustedCIDRs(ips []netip.Addr, trusted []*net.IPNet) error {
	if len(ips) == 0 {
		return netguard.ErrResolveHost
	}
	for _, addr := range ips {
		ip := net.ParseIP(addr.String())
		if err := netguard.ValidatePublicIP(ip); err != nil {
			if !IPInCIDRs(ip, trusted) {
				return err
			}
		}
	}
	return nil
}

// ResolveHostAddrs resolves a host to a deduplicated set of IP addresses.
func ResolveHostAddrs(ctx context.Context, host string) ([]netip.Addr, error) {
	host = netguard.NormalizeHost(host)
	if host == "" {
		return nil, netguard.ErrResolveHost
	}
	if ip := net.ParseIP(host); ip != nil {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return nil, netguard.ErrResolveHost
		}
		return []netip.Addr{addr.Unmap()}, nil
	}

	ips, err := netguard.ResolveHostIPs(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, netguard.ErrResolveHost
	}
	seen := make(map[netip.Addr]struct{}, len(ips))
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return nil, netguard.ErrResolveHost
		}
		addr = addr.Unmap()
		if _, ok := seen[addr]; ok {
			continue
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
	}
	if len(out) == 0 {
		return nil, netguard.ErrResolveHost
	}
	return out, nil
}

// IPInCIDRs reports whether ip falls within any of the given CIDRs.
func IPInCIDRs(ip net.IP, cidrs []*net.IPNet) bool {
	for _, cidr := range cidrs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}
