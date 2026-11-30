package hooks

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

var fullResources = corev1.ResourceList{
	corev1.ResourceCPU:    resource.MustParse("100m"),
	corev1.ResourceMemory: resource.MustParse("128Mi"),
}

func TestValidatePodResourceRequests(t *testing.T) {
	cpu := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}
	memory := corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}
	requests := corev1.ResourceRequirements{Requests: fullResources}
	cpuOnly := corev1.ResourceRequirements{Requests: cpu}
	memoryOnly := corev1.ResourceRequirements{Requests: memory}
	limitsOnly := corev1.ResourceRequirements{Limits: fullResources}
	complete := corev1.Container{Name: "app", Resources: requests}
	empty := corev1.Container{Name: "empty"}

	tests := []struct {
		name           string
		podResources   *corev1.ResourceRequirements
		containers     []corev1.Container
		initContainers []corev1.Container
		want           []string
	}{
		{
			name:           "pod level",
			podResources:   &requests,
			containers:     []corev1.Container{empty},
			initContainers: []corev1.Container{empty},
		},
		{
			name:           "container level",
			containers:     []corev1.Container{complete},
			initContainers: []corev1.Container{complete},
		},
		{
			name:           "mixed CPU and memory",
			podResources:   &cpuOnly,
			containers:     []corev1.Container{{Name: "app", Resources: memoryOnly}},
			initContainers: []corev1.Container{{Name: "init", Resources: memoryOnly}},
		},
		{
			name:       "limits are not checked",
			containers: []corev1.Container{complete},
		},
		{
			name:       "missing in one container",
			containers: []corev1.Container{complete, {Name: "sidecar", Resources: memoryOnly}},
			want: []string{
				"spec.containers[sidecar].resources.requests.cpu is not set at Pod or container level",
			},
		},
		{
			name:           "missing in init container",
			podResources:   &cpuOnly,
			containers:     []corev1.Container{complete},
			initContainers: []corev1.Container{{Name: "init", Resources: cpuOnly}},
			want: []string{
				"spec.initContainers[init].resources.requests.memory is not set at Pod or container level",
			},
		},
		{
			name:       "no resources",
			containers: []corev1.Container{empty},
			want: []string{
				"spec.containers[empty].resources.requests.cpu is not set at Pod or container level",
				"spec.containers[empty].resources.requests.memory is not set at Pod or container level",
			},
		},
		{
			name:         "limits do not satisfy requests",
			podResources: &limitsOnly,
			containers:   []corev1.Container{{Name: "app", Resources: limitsOnly}},
			want: []string{
				"spec.containers[app].resources.requests.cpu is not set at Pod or container level",
				"spec.containers[app].resources.requests.memory is not set at Pod or container level",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{Spec: corev1.PodSpec{
				Resources:      tt.podResources,
				Containers:     tt.containers,
				InitContainers: tt.initContainers,
				// Ephemeral containers are excluded from the check.
				EphemeralContainers: []corev1.EphemeralContainer{{
					EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug"},
				}},
			}}
			if got := validatePodResourceRequests(pod); !slices.Equal(got, tt.want) {
				t.Errorf("validatePodResourceRequests() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPodValidatorResourceRequestPolicy(t *testing.T) {
	decoder := admission.NewDecoder(clientgoscheme.Scheme)
	tests := []struct {
		name         string
		permissive   bool
		dryRun       bool
		complete     bool
		operation    admissionv1.Operation
		wantAllowed  bool
		wantWarnings int
		wantCount    float64
	}{
		{name: "warn", permissive: true, operation: admissionv1.Create, wantAllowed: true, wantWarnings: 2, wantCount: 1},
		{name: "deny", operation: admissionv1.Create, wantCount: 1},
		{name: "complete", complete: true, operation: admissionv1.Create, wantAllowed: true},
		{name: "dry-run-warn", permissive: true, dryRun: true, operation: admissionv1.Create, wantAllowed: true, wantWarnings: 2},
		{name: "dry-run-deny", dryRun: true, operation: admissionv1.Create},
		{name: "update", operation: admissionv1.Update, wantAllowed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			namespace := "test-resource-request-policy-" + tt.name
			t.Cleanup(func() {
				podMissingResourceRequestsTotal.DeletePartialMatch(prometheus.Labels{"namespace": namespace})
			})
			pod := &corev1.Pod{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app", Image: "quay.io/cybozu/ubuntu"}},
			}}
			if tt.complete {
				pod.Spec.Resources = &corev1.ResourceRequirements{Requests: fullResources}
			}
			raw, err := json.Marshal(pod)
			if err != nil {
				t.Fatal(err)
			}
			v := &podValidator{
				decoder:                   decoder,
				validPrefixes:             []string{"quay.io/cybozu/"},
				resourceRequestPermissive: tt.permissive,
			}
			resp := v.Handle(t.Context(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
				Namespace: namespace,
				Operation: tt.operation,
				DryRun:    &tt.dryRun,
				Object:    runtime.RawExtension{Raw: raw},
			}})
			if resp.Allowed != tt.wantAllowed || len(resp.Warnings) != tt.wantWarnings {
				t.Errorf("Allowed = %t, warnings = %v; want Allowed = %t, %d warnings", resp.Allowed, resp.Warnings, tt.wantAllowed, tt.wantWarnings)
			}

			if got := testutil.ToFloat64(podMissingResourceRequestsTotal.WithLabelValues(namespace)); got != tt.wantCount {
				t.Errorf("counter = %v, want %v", got, tt.wantCount)
			}
		})
	}
}
