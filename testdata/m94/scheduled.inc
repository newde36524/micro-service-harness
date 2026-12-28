
// RegisterCompensation registers a periodic scan on an isolated worker queue.
func RegisterCompensation(s *asynq.Scheduler, queue, spec string) (string, error) {
 return s.Register(spec, asynq.NewTask("relay:scan",nil), asynq.Queue(queue),asynq.MaxRetry(0))
}

// RunCompensation returns whether this instance acquired the scan lease.
func (p *Relay) RunCompensation(ctx context.Context, store *redis.Redis, key string) (bool,error) {
 lease:=redis.NewRedisLock(store,key)
 lease.SetExpire(2)
 ok,err:=lease.AcquireCtx(ctx)
 if err!=nil||!ok{return false,err}
 defer lease.ReleaseCtx(context.WithoutCancel(ctx))
 return true,p.ScanPending(ctx)
}
