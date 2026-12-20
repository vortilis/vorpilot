// cloud_aws_regions.go — the regions the AWS provider offers when a profile
// may not list them (ec2:DescribeRegions refused: an EKS-only role needs no
// such permission), and the names the region list shows.
//
// The table is botocore's partitions.json (partitions aws, aws-cn,
// aws-us-gov) as of the AWS CLI 2.31 line. A region newer than the table is
// still listed when the profile may list regions, only without its name, and
// can be typed in the wizard's scope step otherwise. The European Sovereign
// Cloud and the isolated partitions have no table here: a profile of theirs
// that may not list regions is offered its own region only.
package backend

import (
	"regexp"
	"sort"
	"strings"
)

// awsRegion is a region as the wizard knows it.
type awsRegion struct {
	id, name string
}

// awsPartitionRegions are the regions of each partition, by partition.
var awsPartitionRegions = map[string][]awsRegion{
	"aws": {
		{"af-south-1", "Africa (Cape Town)"},
		{"ap-east-1", "Asia Pacific (Hong Kong)"},
		{"ap-east-2", "Asia Pacific (Taipei)"},
		{"ap-northeast-1", "Asia Pacific (Tokyo)"},
		{"ap-northeast-2", "Asia Pacific (Seoul)"},
		{"ap-northeast-3", "Asia Pacific (Osaka)"},
		{"ap-south-1", "Asia Pacific (Mumbai)"},
		{"ap-south-2", "Asia Pacific (Hyderabad)"},
		{"ap-southeast-1", "Asia Pacific (Singapore)"},
		{"ap-southeast-2", "Asia Pacific (Sydney)"},
		{"ap-southeast-3", "Asia Pacific (Jakarta)"},
		{"ap-southeast-4", "Asia Pacific (Melbourne)"},
		{"ap-southeast-5", "Asia Pacific (Malaysia)"},
		{"ap-southeast-6", "Asia Pacific (New Zealand)"},
		{"ap-southeast-7", "Asia Pacific (Thailand)"},
		{"ca-central-1", "Canada (Central)"},
		{"ca-west-1", "Canada West (Calgary)"},
		{"eu-central-1", "Europe (Frankfurt)"},
		{"eu-central-2", "Europe (Zurich)"},
		{"eu-north-1", "Europe (Stockholm)"},
		{"eu-south-1", "Europe (Milan)"},
		{"eu-south-2", "Europe (Spain)"},
		{"eu-west-1", "Europe (Ireland)"},
		{"eu-west-2", "Europe (London)"},
		{"eu-west-3", "Europe (Paris)"},
		{"il-central-1", "Israel (Tel Aviv)"},
		{"me-central-1", "Middle East (UAE)"},
		{"me-south-1", "Middle East (Bahrain)"},
		{"me-west-1", "Middle East (Saudi Arabia)"},
		{"mx-central-1", "Mexico (Central)"},
		{"sa-east-1", "South America (Sao Paulo)"},
		{"sa-west-1", "South America (Chile)"},
		{"us-east-1", "US East (N. Virginia)"},
		{"us-east-2", "US East (Ohio)"},
		{"us-west-1", "US West (N. California)"},
		{"us-west-2", "US West (Oregon)"},
	},
	"aws-cn": {
		{"cn-north-1", "China (Beijing)"},
		{"cn-northwest-1", "China (Ningxia)"},
	},
	"aws-us-gov": {
		{"us-gov-east-1", "AWS GovCloud (US-East)"},
		{"us-gov-west-1", "AWS GovCloud (US-West)"},
	},
}

// awsRegionID is the shape of a region id in any partition (us-east-1,
// us-gov-west-1, cn-north-1, eusc-de-east-1): checked before it is passed.
var awsRegionID = regexp.MustCompile(`^[a-z]{2,4}(-[a-z]+)+-[0-9]{1,2}$`)

// awsRegionNames are the known regions' names, by id.
var awsRegionNames = func() map[string]string {
	names := map[string]string{}
	for _, regions := range awsPartitionRegions {
		for _, r := range regions {
			names[r.id] = r.name
		}
	}
	return names
}()

// awsPartitionPrefixes tell a region's partition by its prefix, the longer
// prefixes first (us-isob- before us-iso-); botocore's regionRegex values.
var awsPartitionPrefixes = []struct{ prefix, partition string }{
	{"us-gov-", "aws-us-gov"},
	{"us-isob-", "aws-iso-b"},
	{"us-isof-", "aws-iso-f"},
	{"us-iso-", "aws-iso"},
	{"eu-isoe-", "aws-iso-e"},
	{"eusc-", "aws-eusc"},
	{"cn-", "aws-cn"},
}

// awsPartition is the partition region belongs to; "aws" when unknown.
func awsPartition(region string) string {
	for _, p := range awsPartitionPrefixes {
		if strings.HasPrefix(region, p.prefix) {
			return p.partition
		}
	}
	return "aws"
}

// awsRegionScopes are regions as scopes, by id, with their names; home (the
// profile's region) is marked the default and added when the list lacks it.
func awsRegionScopes(ids []string, home string) []CloudScope {
	seen := map[string]bool{}
	scopes := make([]CloudScope, 0, len(ids)+1)
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		scopes = append(scopes, CloudScope{ID: id, Label: id, Detail: awsRegionNames[id], Default: id == home})
	}
	for _, id := range ids {
		add(id)
	}
	add(home)
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].ID < scopes[j].ID })
	return scopes
}

// awsKnownRegions are the ids of the regions of region's partition; none for
// a partition without a table.
func awsKnownRegions(region string) []string {
	regions := awsPartitionRegions[awsPartition(region)]
	ids := make([]string, 0, len(regions))
	for _, r := range regions {
		ids = append(ids, r.id)
	}
	return ids
}
