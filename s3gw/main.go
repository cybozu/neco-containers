package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/cybozu-go/log"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	flag "github.com/spf13/pflag"
)

var (
	bucketHost     string
	bucketPort     string
	bucketHostPort string
	bucketName     string
	bucketRegion   string
	awsCredentials aws.Credentials
)

const metricsNamespace = "s3gw"

var (
	requestsCounter = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: metricsNamespace,
			Name:      "request_count_total",
			Help:      "A counter for requests to the wrapped handler.",
		},
		[]string{"code", "method", "handler"},
	)
	durationHistogram = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: metricsNamespace,
			Name:      "request_duration_seconds",
			Help:      "A histogram of latencies for requests.",
			Buckets:   []float64{.25, .5, 1, 2.5, 5, 10, 25, 50, 100},
		},
		[]string{"code", "method", "handler"},
	)
)

func init() {
	prometheus.MustRegister(requestsCounter)
	prometheus.MustRegister(durationHistogram)
}

var (
	flagUsePathStyle bool
	flagListen       string
	flagHostsAllow   string
	flagHostsDeny    string
	flagReadTimeout  time.Duration
)

func init() {
	flag.BoolVar(&flagUsePathStyle, "use-path-style", false, "use path style bucket name")
	flag.StringVar(&flagListen, "listen", ":80", "addr:port to listen to")
	flag.StringVar(&flagHostsAllow, "hosts-allow", "", "subnets allowed to access to this gw, separated by comma")
	flag.StringVar(&flagHostsDeny, "hosts-deny", "", "subnets denied to access to this gw, separated by comma")
	flag.DurationVar(&flagReadTimeout, "read-timeout", 30*time.Second, "read timeout for each requests as a http server.")
}

func main() {
	flag.Parse()

	// names of envs which must not be empty
	envNames := []string{
		"BUCKET_HOST",
		"BUCKET_NAME",
		"BUCKET_REGION",
		"AWS_ACCESS_KEY_ID",
		"AWS_SECRET_ACCESS_KEY",
	}
	emptyEnvNames := []string{}
	for _, n := range envNames {
		if os.Getenv(n) == "" {
			emptyEnvNames = append(emptyEnvNames, n)
		}
	}
	if len(emptyEnvNames) != 0 {
		log.ErrorExit(fmt.Errorf("some environment variables are empty: %v", emptyEnvNames))
	}

	bucketHost = os.Getenv("BUCKET_HOST")
	bucketName = os.Getenv("BUCKET_NAME")
	bucketPort = os.Getenv("BUCKET_PORT")
	bucketRegion = os.Getenv("BUCKET_REGION")
	awsCredentials.AccessKeyID = os.Getenv("AWS_ACCESS_KEY_ID")
	awsCredentials.SecretAccessKey = os.Getenv("AWS_SECRET_ACCESS_KEY")

	if bucketPort == "" {
		bucketHostPort = bucketHost
	} else {
		bucketHostPort = bucketHost + ":" + bucketPort
	}

	allowdeny, err := ParseAllowDeny(flagHostsAllow, flagHostsDeny)
	if err != nil {
		log.ErrorExit(err)
	}

	client = s3.NewFromConfig(aws.Config{
		Region:      bucketRegion,
		Credentials: credentialsProvider{},
	}, func(opts *s3.Options) {
		opts.BaseEndpoint = aws.String("http://" + bucketHostPort + "/")
		opts.UsePathStyle = flagUsePathStyle
	})
	tmClient = transfermanager.New(client, func(opts *transfermanager.Options) {
		opts.Concurrency = 1
		opts.PartSizeBytes = partSize
	})
	mux := http.NewServeMux()
	server := &http.Server{
		Handler:     mux,
		Addr:        flagListen,
		ReadTimeout: flagReadTimeout,
	}

	listHandler := promhttp.InstrumentHandlerCounter(requestsCounter.MustCurryWith(prometheus.Labels{"handler": "list"}),
		promhttp.InstrumentHandlerDuration(durationHistogram.MustCurryWith(prometheus.Labels{"handler": "list"}),
			http.HandlerFunc(listHandlerFunc)))
	objectHandler := promhttp.InstrumentHandlerCounter(requestsCounter.MustCurryWith(prometheus.Labels{"handler": "object"}),
		promhttp.InstrumentHandlerDuration(durationHistogram.MustCurryWith(prometheus.Labels{"handler": "object"}),
			http.HandlerFunc(objectHandlerFunc)))
	mux.HandleFunc("/bucket/", func(res http.ResponseWriter, req *http.Request) {
		if !allowdeny.IsAllowedHostPort(req.RemoteAddr) {
			res.WriteHeader(http.StatusForbidden)
			return
		}
		if req.URL.Path == "/bucket/" {
			listHandler(res, req)
		} else {
			objectHandler(res, req)
		}
	})

	mux.HandleFunc("/health", healthHandler)
	mux.Handle("/metrics", promhttp.Handler())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	l, err := net.Listen("tcp", server.Addr)
	if err != nil {
		log.ErrorExit(err)
	}

	if err := run(ctx, server, l); err != nil {
		log.ErrorExit(err)
	}
}

// run serves HTTP requests on l until ctx is canceled, then shuts down the server gracefully.
// It returns nil if the server is shut down by the cancellation of ctx.
func run(ctx context.Context, server *http.Server, l net.Listener) error {
	//nolint:errcheck
	log.Info("starting...", nil)

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(l)
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	//nolint:errcheck
	log.Info("shutting down...", map[string]any{
		"cause": context.Cause(ctx).Error(),
	})
	// ctx has already been canceled, so use a new context.
	// No timeout is set to wait for all in-flight requests to complete.
	if err := server.Shutdown(context.Background()); err != nil {
		return err
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
