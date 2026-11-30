package hooks

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// +kubebuilder:webhook:path=/validate-pod,mutating=false,failurePolicy=fail,sideEffects=None,groups="",resources=pods,verbs=create,versions=v1,name=vpod.kb.io,admissionReviewVersions={v1,v1beta1}
// +kubebuilder:webhook:path=/validate-pod,mutating=false,failurePolicy=fail,sideEffects=None,groups="",resources=pods/ephemeralcontainers,verbs=update,versions=v1,name=vpodephemeralcontainer.kb.io,admissionReviewVersions={v1,v1beta1}

var podMissingResourceRequestsTotal = prometheus.NewCounterVec(
	prometheus.CounterOpts{
		Name: "neco_admission_pod_missing_resource_requests_total",
		Help: "Number of Pod creation requests with missing CPU or memory resource requests.",
	},
	[]string{"namespace"},
)

func init() {
	metrics.Registry.MustRegister(podMissingResourceRequestsTotal)
}

type podValidator struct {
	client                    client.Client
	decoder                   admission.Decoder
	validPrefixes             []string
	imagePermissive           bool
	resourceRequestPermissive bool
}

// NewPodValidator creates a webhook handler for Pod.
func NewPodValidator(c client.Client, dec admission.Decoder, validImagePrefixes []string, imagePermissive, resourceRequestPermissive bool) (http.Handler, error) {
	// An empty prefix matches every image, so it must be a misconfiguration.
	if slices.Contains(validImagePrefixes, "") {
		return nil, fmt.Errorf("valid image prefixes must not contain an empty string: %q", validImagePrefixes)
	}
	v := &podValidator{
		client:                    c,
		decoder:                   dec,
		validPrefixes:             validImagePrefixes,
		imagePermissive:           imagePermissive,
		resourceRequestPermissive: resourceRequestPermissive,
	}
	return &webhook.Admission{Handler: v}, nil
}

func (v *podValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	po := &corev1.Pod{}
	err := v.decoder.Decode(req, po)
	if err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	images := make([]string, 0)
	for _, c := range po.Spec.Containers {
		images = append(images, c.Image)
	}
	for _, c := range po.Spec.InitContainers {
		images = append(images, c.Image)
	}
	for _, c := range po.Spec.EphemeralContainers {
		images = append(images, c.Image)
	}
	var warnings []string
OUTER:
	for _, image := range images {
		for _, prefix := range v.validPrefixes {
			if strings.HasPrefix(image, prefix) {
				continue OUTER
			}
		}

		if v.imagePermissive {
			warnings = append(warnings, "image "+image+" is not trusted")
		} else {
			return admission.Denied("untrustworthy image " + image)
		}
	}

	// Resource requests and limits cannot be removed after Pod creation,
	// so validation is only needed on CREATE.
	if req.Operation == admissionv1.Create {
		requestWarnings := validatePodResourceRequests(po)
		if len(requestWarnings) > 0 {
			if !ptr.Deref(req.DryRun, false) {
				podMissingResourceRequestsTotal.WithLabelValues(req.Namespace).Inc()
				log.FromContext(ctx).Info("Pod has missing resource requests", "pod", po.Name, "warnings", requestWarnings)
			}
			if !v.resourceRequestPermissive {
				return admission.Denied(strings.Join(requestWarnings, "; "))
			}
			warnings = append(warnings, requestWarnings...)
		}
	}

	if len(warnings) > 0 {
		return admission.Allowed("warning").WithWarnings(warnings...)
	}

	return admission.Allowed("ok")
}

// validatePodResourceRequests checks that CPU and memory requests are set
// at either Pod or container level for all regular and init containers.
func validatePodResourceRequests(pod *corev1.Pod) []string {
	var podRequests corev1.ResourceList
	if pod.Spec.Resources != nil {
		podRequests = pod.Spec.Resources.Requests
	}

	var warnings []string
	check := func(containers []corev1.Container, field string) {
		for _, c := range containers {
			for _, name := range []corev1.ResourceName{corev1.ResourceCPU, corev1.ResourceMemory} {
				if !hasResource(name, podRequests, c.Resources.Requests) {
					warnings = append(warnings, fmt.Sprintf("spec.%s[%s].resources.requests.%s is not set at Pod or container level", field, c.Name, name))
				}
			}
		}
	}
	check(pod.Spec.Containers, "containers")
	check(pod.Spec.InitContainers, "initContainers")
	return warnings
}

func hasResource(name corev1.ResourceName, pod, container corev1.ResourceList) bool {
	_, podHas := pod[name]
	_, containerHas := container[name]
	return podHas || containerHas
}
