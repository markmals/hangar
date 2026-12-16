package service

import (
	"slices"
	"time"

	"github.com/actions/scaleset"
)

// pendingOfferMaxAge is how long a session keeps an offer it has no slot for.
const pendingOfferMaxAge = 10 * time.Minute

// pendingOffers are the jobs a session was offered but had no free slot for,
// oldest first. GitHub does not offer an acknowledged job again, so the
// session acquires them itself as slots free. Only the session loop's
// goroutine touches them.
type pendingOffers struct {
	offers []pendingOffer
}

type pendingOffer struct {
	job       *scaleset.JobAvailable
	offeredAt time.Time
}

// add keeps the jobs not already pending.
func (p *pendingOffers) add(jobs []*scaleset.JobAvailable, at time.Time) {
	for _, job := range jobs {
		if !p.has(job.RunnerRequestID) {
			p.offers = append(p.offers, pendingOffer{job: job, offeredAt: at})
		}
	}
}

func (p *pendingOffers) has(requestID int64) bool {
	return slices.ContainsFunc(p.offers, func(offer pendingOffer) bool { return offer.job.RunnerRequestID == requestID })
}

// drop forgets the job's offer, if one is pending.
func (p *pendingOffers) drop(requestID int64) {
	p.offers = slices.DeleteFunc(p.offers, func(offer pendingOffer) bool { return offer.job.RunnerRequestID == requestID })
}

// expire forgets the offers made before cutoff.
func (p *pendingOffers) expire(cutoff time.Time) {
	p.offers = slices.DeleteFunc(p.offers, func(offer pendingOffer) bool { return offer.offeredAt.Before(cutoff) })
}

// oldest returns the n oldest offers' jobs.
func (p *pendingOffers) oldest(n int) []*scaleset.JobAvailable {
	jobs := make([]*scaleset.JobAvailable, n)
	for i, offer := range p.offers[:n] {
		jobs[i] = offer.job
	}
	return jobs
}

// dropOldest forgets the n oldest offers.
func (p *pendingOffers) dropOldest(n int) {
	p.offers = slices.Delete(p.offers, 0, n)
}

func (p *pendingOffers) size() int { return len(p.offers) }
