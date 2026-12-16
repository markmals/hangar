package service

import (
	"slices"
	"sync"
	"time"

	"github.com/actions/scaleset"
)

// pendingOfferMaxAge is how long a session keeps an offer it has no room for.
const pendingOfferMaxAge = 10 * time.Minute

// pendingOffers are the jobs a session was offered but had no room to
// acquire, oldest first. GitHub does not offer an acknowledged job again, so
// the session acquires them itself as room frees. The session loop changes
// them; drain checks read them.
type pendingOffers struct {
	mu     sync.Mutex
	offers []pendingOffer
}

type pendingOffer struct {
	job       *scaleset.JobAvailable
	offeredAt time.Time
}

// add keeps the jobs not already pending.
func (p *pendingOffers) add(jobs []*scaleset.JobAvailable, at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, job := range jobs {
		pending := slices.ContainsFunc(p.offers, func(offer pendingOffer) bool { return offer.job.RunnerRequestID == job.RunnerRequestID })
		if !pending {
			p.offers = append(p.offers, pendingOffer{job: job, offeredAt: at})
		}
	}
}

// inherit takes over the offers of a stopped loop.
func (p *pendingOffers) inherit(from *pendingOffers) {
	from.mu.Lock()
	offers := from.offers
	from.offers = nil
	from.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.offers = offers
}

// drop forgets the job's offer, if one is pending.
func (p *pendingOffers) drop(requestID int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.offers = slices.DeleteFunc(p.offers, func(offer pendingOffer) bool { return offer.job.RunnerRequestID == requestID })
}

// expire forgets the offers made before cutoff.
func (p *pendingOffers) expire(cutoff time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.offers = slices.DeleteFunc(p.offers, func(offer pendingOffer) bool { return offer.offeredAt.Before(cutoff) })
}

// oldest returns the n oldest offers' jobs.
func (p *pendingOffers) oldest(n int) []*scaleset.JobAvailable {
	p.mu.Lock()
	defer p.mu.Unlock()
	jobs := make([]*scaleset.JobAvailable, n)
	for i, offer := range p.offers[:n] {
		jobs[i] = offer.job
	}
	return jobs
}

// dropOldest forgets the n oldest offers.
func (p *pendingOffers) dropOldest(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.offers = slices.Delete(p.offers, 0, n)
}

func (p *pendingOffers) size() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.offers)
}
